"""로컬 추론 서버 연결 배치 시험. 컨테이너는 띄우지 않고 Compose 렌더링과 파일만 본다.

deploy/product/README.md '로컬 추론 서버 연결'의 배치를 고정한다. 기본 설치에는 모델 전용망이 없다. 전용망 overlay는
preparation만 고정 주소로 internal 망에 붙이고, 서버 예시는 그 망에만 고정 주소로 붙으며 포트 공개·권한 상승이 없다.
별도 프로젝트(배치 B)의 외부 망 이름은 제품 쪽 전용망 이름과 같다. 점검 도구는 제품 이미지에 들어간다.
"""

import ipaddress
import json
import os
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
PRODUCT = ROOT / "deploy/product"
COMPOSE = PRODUCT / "compose.yaml"
NETWORK = PRODUCT / "compose.local-model.yaml"
EXTERNAL = PRODUCT / "compose.local-model-external.yaml"
SERVERS = {"ollama": PRODUCT / "compose.local-model-ollama.example.yaml", "vllm": PRODUCT / "compose.local-model-vllm.example.yaml"}
DOCKERFILE = PRODUCT / "Dockerfile"
README = PRODUCT / "README.md"
ENGINE, MODEL, NET = "preparation", "local-model", "local_model"
SUBNET = ipaddress.ip_network("172.31.246.0/24")
# 서버 예시의 필수 변수. 값은 렌더링용 가짜다(이미지를 받지 않는다).
SERVER_ENV = {
    "LOCAL_MODEL_IMAGE": "example.invalid/server@sha256:" + "0" * 64,
    "LOCAL_MODEL_CONTEXT_LENGTH": "131072",
    "LOCAL_MODEL_DATA": "/srv/local-model",
    "LOCAL_MODEL_DIR": "weights",
    "LOCAL_MODEL_NAME": "operator-model",
    "LOCAL_MODEL_TOOL_PARSER": "operator-parser",
}


def render(files, project=None, extra_env=None, expect_ok=True):
    docker = shutil.which(os.environ.get("E2_DOCKER_CLI", "docker"))
    if not docker:
        if os.environ.get("CI"):
            raise AssertionError("CI에 Docker Compose CLI가 없다")
        raise unittest.SkipTest("Docker Compose CLI unavailable")
    with tempfile.TemporaryDirectory() as tmp:
        install, password = Path(tmp, "install.json"), Path(tmp, "password")
        install.write_text("{}", encoding="utf-8")
        password.write_text("x", encoding="utf-8")
        synthetic = {"PRODUCT_SOURCE_SHA": "a" * 40, "PRODUCT_INSTALL_FILE": str(install), "PRODUCT_POSTGRES_PASSWORD_FILE": str(password)}
        synthetic.update(extra_env or {})
        env = {k: v for k, v in os.environ.items() if not k.startswith(("EXPLORE_", "PRODUCT_", "LOCAL_MODEL_"))}
        env.update(synthetic)
        env["WSLENV"] = ":".join(filter(None, [env.get("WSLENV", ""), *synthetic]))
        args = [docker, "compose"]
        if project:
            args += ["-p", project]
        for f in files:
            args += ["-f", str(f)]
        result = subprocess.run(args + ["config", "--format", "json"], env=env, text=True, capture_output=True, timeout=30, check=False)
    if not expect_ok:
        return result
    if result.returncode != 0:
        raise AssertionError("Compose render failed: " + result.stderr[:500])
    return json.loads(result.stdout)


class LocalModelCompose(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.base = render([COMPOSE])
        cls.net = render([COMPOSE, NETWORK])
        cls.same = {name: render([COMPOSE, NETWORK, path], extra_env=SERVER_ENV) for name, path in SERVERS.items()}
        cls.separate = {name: render([EXTERNAL, path], project="abc2lab-local-model", extra_env=SERVER_ENV) for name, path in SERVERS.items()}

    def test_default_install_has_no_model_network(self):
        self.assertNotIn(NET, self.base["networks"])
        self.assertNotIn(NET, self.base["services"][ENGINE]["networks"])
        self.assertNotIn(MODEL, self.base["services"])

    def test_overlay_attaches_only_preparation_to_internal_network(self):
        net = self.net["networks"][NET]
        self.assertTrue(net.get("internal"))
        self.assertEqual([ipaddress.ip_network(c["subnet"]) for c in net["ipam"]["config"]], [SUBNET])
        engine = self.net["services"][ENGINE]["networks"]
        self.assertEqual(engine[NET], {"ipv4_address": "172.31.246.12"})
        # 기존 망은 그대로다(전용망은 더하기만 한다).
        self.assertEqual(set(engine) - {NET}, set(self.base["services"][ENGINE]["networks"]))
        on_net = [s for s, v in self.net["services"].items() if NET in (v.get("networks") or {})]
        self.assertEqual(on_net, [ENGINE])
        # 다른 제품 망과 대역이 겹치지 않는다.
        for name, other in self.base["networks"].items():
            for c in (other.get("ipam") or {}).get("config") or []:
                self.assertFalse(ipaddress.ip_network(c["subnet"]).overlaps(SUBNET), name)

    def test_server_examples_stay_on_model_network_without_privileges(self):
        for name, cfg in [*self.same.items(), *[(n + "-separate", c) for n, c in self.separate.items()]]:
            with self.subTest(name):
                svc = cfg["services"][MODEL]
                self.assertEqual(svc["networks"], {NET: {"ipv4_address": "172.31.246.20"}})
                self.assertNotIn("ports", svc)
                self.assertNotIn("network_mode", svc)
                self.assertFalse(svc.get("privileged", False))
                self.assertEqual(svc.get("cap_drop"), ["ALL"])
                self.assertIn("no-new-privileges:true", svc.get("security_opt", []))
                self.assertEqual(svc["image"], SERVER_ENV["LOCAL_MODEL_IMAGE"])
                for v in svc.get("volumes", []):
                    self.assertNotIn("docker.sock", json.dumps(v))
        for name, cfg in self.same.items():
            with self.subTest(name + " same project"):
                on_net = sorted(s for s, v in cfg["services"].items() if NET in (v.get("networks") or {}))
                self.assertEqual(on_net, [MODEL, ENGINE])

    def test_server_examples_require_operator_values(self):
        for name, path in SERVERS.items():
            with self.subTest(name):
                env = dict(SERVER_ENV)
                del env["LOCAL_MODEL_IMAGE"]
                self.assertNotEqual(render([COMPOSE, NETWORK, path], extra_env=env, expect_ok=False).returncode, 0)

    def test_vllm_example_enables_tool_calls_and_context_limit(self):
        cmd = self.same["vllm"]["services"][MODEL]["command"]
        self.assertIn("--enable-auto-tool-choice", cmd)
        self.assertEqual(cmd[cmd.index("--tool-call-parser") + 1], SERVER_ENV["LOCAL_MODEL_TOOL_PARSER"])
        self.assertEqual(cmd[cmd.index("--max-model-len") + 1], SERVER_ENV["LOCAL_MODEL_CONTEXT_LENGTH"])
        self.assertEqual(cmd[cmd.index("--served-model-name") + 1], SERVER_ENV["LOCAL_MODEL_NAME"])

    def test_ollama_example_pins_context_and_single_slot(self):
        env = self.same["ollama"]["services"][MODEL]["environment"]
        self.assertEqual(env["OLLAMA_CONTEXT_LENGTH"], SERVER_ENV["LOCAL_MODEL_CONTEXT_LENGTH"])
        self.assertEqual(env["OLLAMA_NUM_PARALLEL"], "1")

    def test_separate_project_joins_product_network_by_name(self):
        for name, cfg in self.separate.items():
            with self.subTest(name):
                net = cfg["networks"][NET]
                self.assertTrue(net.get("external"))
                self.assertEqual(net["name"], self.net["networks"][NET]["name"])
                self.assertEqual(list(cfg["services"]), [MODEL])


class LocalModelFiles(unittest.TestCase):
    def test_check_tool_is_built_into_product_image(self):
        text = DOCKERFILE.read_text(encoding="utf-8")
        self.assertIn("-o /out/local-model-check ./cmd/local-model-check", text)
        self.assertIn("COPY --from=go-build /out/local-model-check /app/local-model-check", text)

    def test_readme_documents_layouts_and_check(self):
        readme = README.read_text(encoding="utf-8")
        for needle in ["## 로컬 추론 서버 연결", "compose.local-model.yaml", "compose.local-model-external.yaml",
                       "compose.local-model-ollama.example.yaml", "compose.local-model-vllm.example.yaml",
                       "/app/local-model-check", "DOCKER-USER", "usage.prompt_tokens"]:
            self.assertIn(needle, readme)


if __name__ == "__main__":
    unittest.main()
