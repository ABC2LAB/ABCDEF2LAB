"""컨테이너가 여럿인 연습 대상(target_stack): 설정·계획·망 구성·부정 연결·이미지·healthcheck 허용. 실제 docker 없이 본다."""

from __future__ import annotations

import copy
import os
import re
import sys
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))

from runner import DockerPorts, build_spec  # noqa: E402
from runner_checks import check_topology, expected_topology, network_snapshot  # noqa: E402
from runner_config import (  # noqa: E402
    PRACTICE_DIR, SECRET_ENV_NAMES, STACK_IMAGE_ROLE_PREFIX, TARGET_NET, TARGET_SERVICE, RunnerConfigError,
    compose_environment, create_run_directory, parse_runner_config, plan_run, stack_image_env, stack_services,
)
from runner_probe import NEGATIVE, probe_expectations  # noqa: E402
from runner_split_config import SplitConfigError, plan_split_run  # noqa: E402
from runner_window import ENGINE_DB_HEALTHCHECK, judge_events  # noqa: E402
from test_preflight import configuration  # noqa: E402
from test_preservation_record import model_options  # noqa: E402
from test_runner_checks import DAEMON, NET_IDS, PROJECT, facts, raw_world  # noqa: E402
from test_runner import COMPLETE, ROLE_OF, run  # noqa: E402
from test_runner_config import _yaml_without_comments, compose_services, compose_variables, runner_config  # noqa: E402
from test_runner_split_config import split_block  # noqa: E402

IMAGE = {"ref": "example-db@sha256:" + "a" * 64, "id": "sha256:" + "b" * 64}
# 레포의 overlay마다 그 파일이 정의하는 보조 서비스(설정 target_stack.services의 이름과 같아야 한다).
OVERLAYS = {
    "compose.nodegoat.yaml": ("nodegoat-mongo",),
    "compose.crapi.yaml": ("crapi-postgres", "crapi-mongo", "crapi-mailhog", "crapi-gateway", "crapi-identity",
                           "crapi-community", "crapi-workshop"),
}


def stack_block(compose="compose.nodegoat.yaml", services=None):
    names = OVERLAYS[compose] if services is None else services
    return {"compose": compose, "services": {name: dict(IMAGE) for name in names}}


def stack_payload(compose="compose.nodegoat.yaml", **stack):
    payload = runner_config()
    payload.update(observer_format="opaque", observer_path="/", target_stack=stack_block(compose) | stack)
    return payload


class TestConfig(unittest.TestCase):
    def reject(self, payload, code):
        with self.assertRaises(RunnerConfigError) as caught:
            parse_runner_config(payload)
        self.assertIn(code, caught.exception.errors)

    def test_absent_or_null_means_single_container_target(self):
        self.assertIsNone(parse_runner_config(runner_config()).target_stack)
        self.assertIsNone(parse_runner_config(runner_config() | {"target_stack": None}).target_stack)

    def test_valid_stack_names_the_overlay_and_pinned_images(self):
        stack = parse_runner_config(stack_payload()).target_stack
        self.assertEqual(stack.compose, PRACTICE_DIR / "compose.nodegoat.yaml")
        self.assertEqual({name: (image.ref, image.id) for name, image in stack.services.items()},
                         {"nodegoat-mongo": (IMAGE["ref"], IMAGE["id"])})

    def test_only_practice_targets_take_a_stack(self):
        # 공식 대상(점수판)은 컨테이너 하나짜리 망 구성 그대로여야 한다.
        payload = stack_payload()
        payload["observer_format"] = "challenge_scoreboard"
        self.reject(payload, "config.target_stack: PRACTICE_ONLY")

    def test_overlay_must_be_an_existing_practice_file_by_name(self):
        for bad in ("compose.missing.yaml", "../compose.eval.yaml", "/etc/compose.x.yaml", "vampi.Dockerfile", "", 3):
            with self.subTest(bad=bad):
                self.reject(stack_payload(compose="compose.nodegoat.yaml") | {"target_stack": stack_block() | {"compose": bad}},
                            "config.target_stack.compose: INVALID")

    def test_service_names_cannot_take_runner_service_names(self):
        for bad in ("target", "eval-meter", "engine", "engine-db", "eval-obs", "Upper", "a_b", ""):
            with self.subTest(bad=bad):
                self.reject(stack_payload(services={bad: dict(IMAGE)}), "config.target_stack.services: INVALID_NAME")

    def test_services_need_pinned_images_and_known_fields(self):
        self.reject(stack_payload(services={}), "config.target_stack.services: INVALID")
        self.reject(stack_payload(services={"db": {"ref": IMAGE["ref"], "id": "latest"}}),
                    "config.target_stack.services.db.id: INVALID")
        self.reject(stack_payload(extra=1), "config.target_stack: UNKNOWN_FIELDS")
        payload = stack_payload()
        del payload["target_stack"]["services"]
        self.reject(payload, "config.target_stack.services: MISSING")


class TestPlan(unittest.TestCase):
    def test_overlay_images_and_env_follow_the_config(self):
        for compose, names in OVERLAYS.items():
            with self.subTest(compose=compose):
                plan = plan_run(parse_runner_config(stack_payload(compose)), configuration(), "baseline", "b1")
                self.assertEqual(plan.compose_files[-1], PRACTICE_DIR / compose)
                self.assertEqual(stack_services(plan.images), tuple(sorted(names)))
                for name in names:
                    self.assertEqual(plan.compose_env[stack_image_env(name)], IMAGE["ref"])
                    self.assertEqual(plan.images[STACK_IMAGE_ROLE_PREFIX + name].id, IMAGE["id"])

    def test_without_stack_plan_is_unchanged(self):
        plan = plan_run(parse_runner_config(runner_config()), configuration(), "baseline", "b1")
        self.assertEqual(stack_services(plan.images), ())
        self.assertFalse([name for name in plan.compose_env if name.startswith("EVAL_STACK_")])
        self.assertFalse([path for path in plan.compose_files if path.parent == PRACTICE_DIR])

    def test_overlay_reads_only_runner_values_and_no_secrets(self):
        # overlay의 ${VAR}는 러너가 넘기는 이미지 참조뿐이다. 대상 내부 자격은 고정 이미지 안에 있고 비밀 파일에서 읽지 않는다.
        for compose, names in OVERLAYS.items():
            with self.subTest(compose=compose), tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp, "runs")
                root.mkdir(mode=0o700)
                os.chmod(root, 0o700)
                plan = plan_run(parse_runner_config(stack_payload(compose)), configuration(), "baseline", "b1")
                env = compose_environment(plan, create_run_directory(root, "b1"))
                self.assertEqual(compose_variables([PRACTICE_DIR / compose]), {stack_image_env(name) for name in names})
                self.assertLessEqual(compose_variables([PRACTICE_DIR / compose]), set(env))
                self.assertFalse(compose_variables([PRACTICE_DIR / compose]) & SECRET_ENV_NAMES)

    def test_split_ours_refuses_a_stack_instead_of_dropping_it(self):
        payload = stack_payload()
        payload.update(purpose="wiring_check", path_key_file="/srv/eval/path.key", preservation=model_options(),
                       split=split_block())
        config = parse_runner_config(payload)
        baseline = plan_run(config, configuration(), "baseline", "b1")
        self.assertIn(PRACTICE_DIR / "compose.nodegoat.yaml", baseline.compose_files)
        with self.assertRaises(SplitConfigError) as caught:
            plan_split_run(config, config.split, run_id="o1", target_image=baseline.target_image, meter_port=8080,
                           request_cap=800)
        self.assertEqual(caught.exception.errors, ["split.target_stack: UNSUPPORTED"])


class TestOverlayFiles(unittest.TestCase):
    def test_every_practice_overlay_is_listed_here(self):
        self.assertEqual({path.name for path in PRACTICE_DIR.glob("compose*.yaml")}, set(OVERLAYS))

    def test_overlay_defines_exactly_the_stack_services_and_extends_target(self):
        for compose, names in OVERLAYS.items():
            with self.subTest(compose=compose):
                self.assertEqual(compose_services(PRACTICE_DIR / compose), set(names) | {TARGET_SERVICE})

    def test_overlay_services_stay_inside_the_target_net(self):
        for compose in OVERLAYS:
            text = _yaml_without_comments((PRACTICE_DIR / compose).read_text(encoding="utf-8"))
            with self.subTest(compose=compose):
                # publish·호스트 mount·빌드·자동 재시작·다른 망·추가 권한이 없어야 한다(회차 격리 조건).
                for key in ("ports:", "volumes:", "build:", "restart:", "network_mode:", "privileged:", "cap_add:", "extra_hosts:",
                            "env_file:", "pid:"):
                    self.assertNotIn(key, text)
                self.assertEqual(set(re.findall(r"\b([a-z_]+_net)\b", text)), {TARGET_NET})
                self.assertNotRegex(text, r"(?m)^networks:")
                # 이미지는 러너가 넘긴 고정 참조만 쓴다(target은 compose.eval.yaml의 EVAL_TARGET_IMAGE 그대로).
                images = re.findall(r"(?m)^\s+image:\s*(\S+)", text)
                self.assertEqual(len(images), len(OVERLAYS[compose]))
                self.assertTrue(all(image.startswith("${EVAL_STACK_IMAGE_") for image in images))

    def test_overlay_carries_no_credentials(self):
        for compose in OVERLAYS:
            text = _yaml_without_comments((PRACTICE_DIR / compose).read_text(encoding="utf-8"))
            with self.subTest(compose=compose):
                self.assertNotRegex(text, r"(?i)(password|passwd|_pass\b|secret|_key\b|token|mongodb://[^/\s]*@)")


def stack_world(names=("nodegoat-mongo",)):
    """기대 구성 + 대상 망에만 붙은 보조 서비스 컨테이너."""
    networks, containers = copy.deepcopy(raw_world())
    target_net = next(n for n in networks if n["Labels"]["com.docker.compose.network"] == TARGET_NET)
    for index, name in enumerate(names):
        container_id = f"{0xabc000 + index:064x}"
        target_net["Containers"][container_id] = {"Name": f"{PROJECT}-{name}-1", "IPv4Address": f"172.31.0.{50 + index}/16",
                                                  "IPv6Address": ""}
        containers.append({"id": container_id, "project": PROJECT, "service": name, "image": IMAGE["id"], "running": True,
                           "started_at": "2026-11-02T01:00:00.123456789Z", "restart_count": 0,
                           "ports": {"27017/tcp": None},
                           "networks": {f"{PROJECT}_{TARGET_NET}": {"NetworkID": NET_IDS[TARGET_NET], "IPAddress": "x"}},
                           "network_mode": f"{PROJECT}_{TARGET_NET}", "pid_mode": ""})
    return networks, containers


class TestTopologyAndProbes(unittest.TestCase):
    def setUp(self):
        self.config = parse_runner_config(stack_payload())
        self.plan = plan_run(self.config, configuration(), "ours", "ours-1")
        self.expected = expected_topology(self.config, self.plan)

    def test_stack_services_join_the_target_net_only(self):
        self.assertIn("nodegoat-mongo", self.expected.networks[TARGET_NET].members)
        self.assertEqual(self.expected.publishes["nodegoat-mongo"], frozenset())
        for key, network in self.expected.networks.items():
            if key != TARGET_NET:
                self.assertNotIn("nodegoat-mongo", network.members)
        self.assertEqual(check_topology(self.expected, PROJECT, *facts(*stack_world())), [])

    def test_missing_extra_or_misplaced_stack_service_is_a_violation(self):
        self.assertIn("service.nodegoat-mongo: MISSING", check_topology(self.expected, PROJECT, *facts(*raw_world())))
        networks, containers = stack_world(("nodegoat-mongo", "sidecar"))
        self.assertIn("service.sidecar: UNEXPECTED", check_topology(self.expected, PROJECT, *facts(networks, containers)))
        # 보조 서비스가 엔진 망에도 붙으면 엔진이 계측기를 건너뛰고 대상 DB에 닿는다.
        networks, containers = stack_world()
        engine_net = next(n for n in networks if n["Labels"]["com.docker.compose.network"] == "engine_net")
        mongo = next(c for c in containers if c["service"] == "nodegoat-mongo")
        engine_net["Containers"][mongo["id"]] = {"Name": "x", "IPv4Address": "172.30.0.99/16", "IPv6Address": ""}
        mongo["networks"][f"{PROJECT}_engine_net"] = {"NetworkID": NET_IDS["engine_net"], "IPAddress": "x"}
        self.assertIn("network.engine_net: MEMBERS_MISMATCH", check_topology(self.expected, PROJECT, *facts(networks, containers)))
        # publish도 안 된다.
        networks, containers = stack_world()
        next(c for c in containers if c["service"] == "nodegoat-mongo")["ports"] = {
            "27017/tcp": [{"HostIp": "127.0.0.1", "HostPort": "27017"}]}
        self.assertIn("service.nodegoat-mongo: PUBLISH_MISMATCH",
                      check_topology(self.expected, PROJECT, *facts(networks, containers)))

    def test_engine_must_not_reach_stack_services(self):
        snapshot = network_snapshot(DAEMON, PROJECT, *facts(*stack_world()))
        rows = {row.id: row for row in probe_expectations(self.plan, snapshot)}
        self.assertEqual((rows["stack_ip:172.31.0.50:27017"].target, rows["stack_ip:172.31.0.50:27017"].role),
                         ("172.31.0.50:27017", NEGATIVE))
        for name in ("nodegoat-mongo", f"{PROJECT}-nodegoat-mongo-1"):
            self.assertEqual(rows[f"dns:{name}"].role, NEGATIVE)
        # 보조 서비스가 스냅샷에 없으면 점검을 건너뛰지 않고 준비 오류다.
        plain = network_snapshot(DAEMON, PROJECT, *facts(*raw_world()))
        with self.assertRaises(Exception) as caught:
            probe_expectations(self.plan, plain)
        self.assertEqual(str(caught.exception), "stack_address_unknown")

    def test_without_stack_probe_rows_are_unchanged(self):
        config = parse_runner_config(runner_config())
        plan = plan_run(config, configuration(), "ours", "ours-1")
        rows = probe_expectations(plan, network_snapshot(DAEMON, PROJECT, *facts(*raw_world())))
        self.assertFalse([row.id for row in rows if row.id.startswith("stack_ip:")])


class TestSpecAndHealthchecks(unittest.TestCase):
    def test_spec_carries_stack_image_ids(self):
        config = parse_runner_config(stack_payload("compose.crapi.yaml"))
        plan = plan_run(config, configuration(), "baseline", "b1")
        spec = build_spec(config, plan, configuration(), "0" * 64, "c", 1)
        self.assertEqual(stack_services(spec.image_ids), tuple(sorted(OVERLAYS["compose.crapi.yaml"])))
        self.assertEqual(spec.image_ids[STACK_IMAGE_ROLE_PREFIX + "crapi-identity"], IMAGE["id"])

    def test_ports_read_declared_healthchecks_of_target_and_stack_only(self):
        rendered = {"services": {
            "engine-db": {"healthcheck": {"test": ["CMD-SHELL", "pg_isready"]}},
            "target": {"healthcheck": {"test": ["CMD-SHELL", "curl 0.0.0.0:80/health"]}},
            "crapi-identity": {"healthcheck": {"test": ["CMD", "/app/health.sh"]}},
            "crapi-gateway": {},
            "eval-meter": {"healthcheck": {"test": ["CMD", "/meter", "-health"]}}}}
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp, "runs")
            root.mkdir(mode=0o700)
            os.chmod(root, 0o700)
            config = parse_runner_config(stack_payload("compose.crapi.yaml") | {"runs_root": str(root)})
            plan = plan_run(config, configuration(), "baseline", "b1")
            docker = SimpleNamespace(compose_config=lambda base_args: rendered)
            ports = DockerPorts(config, plan, create_run_directory(root, "b1"), docker=docker, findings=dict,
                                start=lambda: "1", settings=dict)
            # 엔진 DB·계측기 것은 여기서 받지 않는다(엔진 DB는 고정 명령으로 따로 허용, 계측기는 healthcheck exec를 허용하지 않음).
            self.assertEqual(ports.stack_healthchecks(), {"target": "/bin/sh -c curl 0.0.0.0:80/health",
                                                          "crapi-identity": "/app/health.sh "})

    def test_window_allows_only_the_declared_stack_healthcheck(self):
        container = "c" * 64
        start = 1_000_000_000_000_000_000

        def event(action, at):
            return {"Type": "container", "Action": action, "Actor": {"ID": container, "Attributes": {"execID": "e1"}},
                    "time": at // 10**9, "timeNano": at, "scope": "local"}

        allowed = {"crapi-identity": "/app/health.sh ", "engine-db": ENGINE_DB_HEALTHCHECK}

        def judge(command):
            events = [event(f"exec_create: {command}", start + 10), event(f"exec_start: {command}", start + 11),
                      event("exec_die", start + 12)]
            return judge_events(events, start, {}, {container: "crapi-identity"}, frozenset(), frozenset({"engine-db"}),
                                frozenset(), True, healthchecks=allowed)["boundary_events"]

        self.assertEqual(judge("/app/health.sh "), [])
        self.assertNotEqual(judge("/bin/sh -c id"), [])


class TestRun(unittest.TestCase):
    """가짜 포트로 회차 전체를 돈다: 보조 서비스가 있는 회차의 이미지 대조와 구간 안 healthcheck 허용이 실제 흐름에 물려 있는지."""

    LATE = 4_000_000_000_000_000_000  # 구간 안(가짜 시계 기준 한참 뒤)
    HEALTH = "/usr/bin/mongo-ping "

    def spec(self):
        config = parse_runner_config(stack_payload())
        plan = plan_run(config, configuration(), "ours", "ours-1")
        return build_spec(config, plan, configuration(), "t" * 64, "우리@35b", 0, e2_declared_status="proposed")

    def prepare(self, extra=None, healthchecks=None):
        spec = self.spec()

        def mutate(ports, meter, clock):
            def world():
                networks, containers = stack_world()
                for container in containers:
                    role = ROLE_OF.get(container["service"], STACK_IMAGE_ROLE_PREFIX + container["service"])
                    container["image"] = spec.image_ids[role]
                return networks, containers
            ports.world = world

            def declared():
                ports.calls.append("stack_healthchecks")
                return {"nodegoat-mongo": self.HEALTH} if healthchecks is None else healthchecks
            ports.stack_healthchecks = declared
            if extra:
                extra(ports)
        return run(mutate, spec=spec)

    def mongo_exec(self, command):
        mongo = next(c["id"] for c in stack_world()[1] if c["service"] == "nodegoat-mongo")
        return [{"Type": "container", "Action": "exec_create: " + command,
                 "Actor": {"ID": mongo, "Attributes": {"execID": "s1"}}, "timeNano": self.LATE},
                {"Type": "container", "Action": "exec_die", "Actor": {"ID": mongo, "Attributes": {"execID": "s1"}},
                 "timeNano": self.LATE}]

    def test_stack_run_completes_and_reads_healthchecks_before_up(self):
        result, ports, _, evidence = self.prepare(lambda p: setattr(p, "events_list", self.mongo_exec(self.HEALTH)))
        self.assertEqual(result["status"], COMPLETE, result)
        self.assertLess(ports.calls.index("stack_healthchecks"), ports.calls.index("up"))
        self.assertEqual(evidence.files["window-watch.json"]["docker_events"]["boundary_events"], [])
        self.assertEqual(result["images"][STACK_IMAGE_ROLE_PREFIX + "nodegoat-mongo"], IMAGE["id"])

    def test_undeclared_exec_in_a_stack_container_invalidates_the_run(self):
        result, _, _, evidence = self.prepare(lambda p: setattr(p, "events_list", self.mongo_exec("/bin/sh -c id")))
        self.assertNotEqual(result["status"], COMPLETE)
        self.assertNotEqual(evidence.files["window-watch.json"]["docker_events"]["boundary_events"], [])

    def test_engine_db_healthcheck_stays_allowed_with_a_stack(self):
        engine_db = next(c["id"] for c in stack_world()[1] if c["service"] == "engine-db")
        events = [{"Type": "container", "Action": "exec_create: " + ENGINE_DB_HEALTHCHECK,
                   "Actor": {"ID": engine_db, "Attributes": {"execID": "h1"}}, "timeNano": self.LATE},
                  {"Type": "container", "Action": "exec_die", "Actor": {"ID": engine_db, "Attributes": {"execID": "h1"}},
                   "timeNano": self.LATE}]
        result, _, _, evidence = self.prepare(lambda p: setattr(p, "events_list", events))
        self.assertEqual(result["status"], COMPLETE, result)

    def test_stack_container_image_must_match_the_pinned_id(self):
        def swap(networks, containers):
            next(c for c in containers if c["service"] == "nodegoat-mongo")["image"] = "sha256:" + "f" * 64
        result, _, _, evidence = self.prepare(lambda p: setattr(p, "post_world", swap))
        self.assertNotEqual(result["status"], COMPLETE)
        self.assertIn("service.nodegoat-mongo: IMAGE_MISMATCH", evidence.files["post-checks.json"]["image_violations"])

    def test_unreadable_healthcheck_declaration_stops_before_up(self):
        def broken(ports):
            def fail():
                raise ValueError("render")
            ports.stack_healthchecks = fail
        result, ports, _, _ = self.prepare(broken)
        self.assertNotEqual(result["status"], COMPLETE)
        self.assertIn("stack_healthcheck_failed", result["reasons"])
        self.assertNotIn("up", ports.calls)

    def test_run_without_a_stack_never_asks_for_stack_healthchecks(self):
        result, ports, _, _ = run()
        self.assertEqual(result["status"], COMPLETE)
        self.assertNotIn("stack_healthchecks", ports.calls)


if __name__ == "__main__":
    unittest.main()
