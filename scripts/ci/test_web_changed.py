"""Exercise the path gate with real commit ranges, deletions and renames."""

import importlib.util
from pathlib import Path
import posixpath
import re
import subprocess
import tempfile
import unittest
from unittest import mock

spec = importlib.util.spec_from_file_location(
    "web_changed", Path(__file__).with_name("web-changed.py")
)
gate = importlib.util.module_from_spec(spec)
spec.loader.exec_module(gate)


class WebChangedTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(prefix="web-gate-")
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.git("init", "-q")
        self.git("config", "user.name", "CI fixture")
        self.git("config", "user.email", "ci@example.invalid")
        self.write("web/src/page.tsx", "export default 1;\n")
        self.write("docs/example.md", "Example\n")
        self.base = self.commit()

    def git(self, *args):
        return subprocess.check_output(
            ["git", "-c", "commit.gpgsign=false", *args], cwd=self.root
        ).decode().strip()

    def write(self, path, text="changed\n"):
        target = self.root / path
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_text(text)

    def commit(self):
        self.git("add", "-A")
        self.git("commit", "-qm", "test fixture")
        return self.git("rev-parse", "HEAD")

    def changed(self, base=None, head=None):
        head = head or self.git("rev-parse", "HEAD")
        run = subprocess.run

        def in_repo(*args, **kwargs):
            return run(*args, cwd=self.root, **kwargs)

        with mock.patch.object(gate.subprocess, "run", side_effect=in_repo):
            return gate.web_changed(base or self.base, head)

    def test_backend_docs_and_evaluation_only_skip(self):
        for path in ("server/example.go", "docs/guide.md", "scripts/eval/test.py"):
            with self.subTest(path=path):
                self.write(path)
                self.commit()
                self.assertFalse(self.changed())

    def test_contract_json_examples_build(self):
        for path in ("docs/contracts/exact-path-approval.status.example.json",
                     "docs/contracts/diagnosis-run-timing.responses.example.json",
                     "docs/contracts/nested/new-response.json"):
            with self.subTest(path=path):
                before = self.git("rev-parse", "HEAD")
                self.write(path, '{"response":"changed"}\n')
                self.assertTrue(self.changed(base=before, head=self.commit()))

    def test_contract_json_delete_or_rename_out_builds(self):
        path = "docs/contracts/response.json"
        self.write(path, "{}\n")
        before = self.commit()
        self.git("mv", path, "docs/old-response.json")
        self.assertTrue(self.changed(base=before, head=self.commit()))
        self.write(path, "{}\n")
        before = self.commit()
        (self.root / path).unlink()
        self.assertTrue(self.changed(base=before, head=self.commit()))

    def test_rename_into_contract_json_builds(self):
        (self.root / "docs/contracts").mkdir(parents=True)
        self.git("mv", "docs/example.md", "docs/contracts/moved.json")
        self.assertTrue(self.changed(head=self.commit()))

    def test_contract_markdown_and_unrelated_json_skip(self):
        for path in ("docs/contracts/api.md", "docs/evaluation/response.json",
                     "docs/contracts-archive/response.json"):
            with self.subTest(path=path):
                before = self.git("rev-parse", "HEAD")
                self.write(path)
                self.assertFalse(self.changed(base=before, head=self.commit()))

    def test_web_source_assets_config_and_lockfile_build(self):
        for path in ("web/src/page.tsx", "web/public/icon.svg", "web/messages/ko.json",
                     "web/next.config.mjs", "web/package-lock.json"):
            with self.subTest(path=path):
                self.write(path)
                self.commit()
                self.assertTrue(self.changed())

    def test_entire_multi_commit_push_is_checked(self):
        self.write("web/src/page.tsx", "export default 2;\n")
        self.commit()
        self.write("server/example.go")
        self.commit()
        self.assertTrue(self.changed())

    def test_pr_merge_does_not_revalidate_base_only_web_change(self):
        self.git("checkout", "-qb", "feature")
        self.write("server/example.go")
        self.commit()
        self.git("checkout", "-qb", "dev", self.base)
        self.write("web/package-lock.json")
        current_base = self.commit()
        self.git("merge", "-q", "--no-ff", "feature", "-m", "test merge")
        self.assertFalse(self.changed(base=current_base))

    def test_deleted_web_file_builds(self):
        (self.root / "web/src/page.tsx").unlink()
        self.commit()
        self.assertTrue(self.changed())

    def test_rename_out_of_web_builds(self):
        self.git("mv", "web/src/page.tsx", "docs/moved.tsx")
        self.commit()
        self.assertTrue(self.changed())

    def test_rename_into_web_builds(self):
        self.git("mv", "docs/example.md", "web/example.md")
        self.commit()
        self.assertTrue(self.changed())

    def test_newline_in_filename_is_not_a_separator(self):
        self.write("web/src/line\nbreak.tsx")
        self.commit()
        self.assertTrue(self.changed())

    def test_root_build_inputs_build(self):
        for path in ("package-lock.json", ".npmrc", "pnpm-workspace.yaml"):
            with self.subTest(path=path):
                self.write(path)
                self.commit()
                self.assertTrue(self.changed())

    def test_gate_and_workflow_changes_build(self):
        for path in (".github/workflows/ci.yml", "scripts/ci/web-changed.py",
                     "scripts/ci/test_web_changed.py", "web/vercel.json"):
            with self.subTest(path=path):
                self.write(path)
                self.commit()
                self.assertTrue(self.changed())

    def test_product_image_inputs_build(self):
        for path in ("deploy/product/Dockerfile", "deploy/product/Dockerfile.dockerignore"):
            with self.subTest(path=path):
                before = self.git("rev-parse", "HEAD")
                self.write(path)
                self.assertTrue(self.changed(base=before, head=self.commit()))

    def test_deleted_product_image_inputs_build(self):
        for path in ("deploy/product/Dockerfile", "deploy/product/Dockerfile.dockerignore"):
            with self.subTest(path=path):
                self.write(path)
                before = self.commit()
                (self.root / path).unlink()
                self.assertTrue(self.changed(base=before, head=self.commit()))

    def test_product_image_documentation_only_skips(self):
        self.write("deploy/product/README.md")
        self.assertFalse(self.changed(head=self.commit()))

    def test_unchanged_commit_skips(self):
        self.assertFalse(self.changed())

    def test_missing_zero_or_invalid_base_builds(self):
        for base in ("", "0" * 40, "--output=untrusted", "f" * 40):
            with self.subTest(base=base):
                self.assertTrue(gate.web_changed(base, self.base))

    def test_git_error_runs_validation(self):
        with mock.patch.object(gate.subprocess, "run") as run:
            run.return_value = subprocess.CompletedProcess([], 128, stdout=b"")
            self.assertTrue(gate.web_changed(self.base, self.base))

    # 웹 시험이 웹 밖 파일을 읽는 모양(#1238 회귀: 서버에 409 사유를 더했는데 웹 변경이 없어 Web 검증을 건너뜀).
    CANDIDATE_TEST = (
        'import { readdirSync, readFileSync } from "node:fs";\n'
        'const dir = resolve(process.cwd(), "../server");\n'
        "for (const f of readdirSync(dir).filter((n) => /^candidate_verification.*\\.go$/.test(n) && "
        '!n.endsWith("_test.go"))) readFileSync(resolve(dir, f), "utf8");\n'
    )

    def test_server_reason_read_by_web_test_builds(self):
        self.write("web/src/workbench/__tests__/candidate-verification.test.tsx", self.CANDIDATE_TEST)
        self.write("server/candidate_verification_http.go", 'candidateVerificationError(w, 409, "a")\n')
        before = self.commit()
        self.write("server/candidate_verification_http.go",
                   'candidateVerificationError(w, 409, "a")\n'
                   'candidateVerificationError(w, 409, "candidate_session_not_applicable")\n')
        self.assertTrue(self.changed(base=before, head=self.commit()))

    def test_read_forms_follow_files_and_directories(self):
        forms = {
            "literal": 'readFileSync(resolve(process.cwd(), "../diagnosisprep/start_refusal.go"));',
            "helper": 'const goText = (p) => readFileSync(resolve(process.cwd(), "..", p));\n'
                      'goText("learnedlogin/method.go");',
            "join": 'const root = join(process.cwd(), "..");\n'
                    'readFileSync(join(root, "agent", "diagnostic_coverage.go"));',
            "directory": 'readdirSync(join(process.cwd(), "..", "e3contract"));',
            "template": 'readFileSync(`../docs/contracts/${name}.md`);',
            # 보간 뒤에 웹 밖 경로가 오는 읽기(#1252 이동찬 P2).
            "hole": 'const root = process.cwd();\n'
                    'readFileSync(`${root}/../server/candidate_verification_http.go`, "utf8");',
            "hole_root": 'readFileSync(`${process.cwd()}/../e3contract/${name}`);',
        }
        cases = [
            ("literal", "diagnosisprep/start_refusal.go", True),
            ("literal", "diagnosisprep/other.go", False),
            ("helper", "learnedlogin/method.go", True),
            ("join", "agent/diagnostic_coverage.go", True),
            ("join", "agent/other.go", True),
            ("directory", "e3contract/transport.go", True),
            ("directory", "e3contract/nested/run.go", True),
            ("directory", "e3contract/transport_test.go", False),
            ("directory", "e3contract_v2/run.go", False),
            ("template", "docs/contracts/run-outcome-states.md", True),
            ("template", "docs/guide.md", False),
            ("hole", "server/candidate_verification_http.go", True),
            ("hole", "server/other.go", False),
            ("hole_root", "e3contract/transport.go", True),
            ("hole_root", "e3contract_v2/run.go", False),
        ]
        for form, path, want in cases:
            with self.subTest(form=form, path=path):
                self.write(f"web/src/{form}.test.ts", 'import { readFileSync } from "node:fs";\n' + forms[form] + "\n")
                self.write(path, "before\n")
                before = self.commit()
                self.write(path, "after\n")
                self.assertEqual(self.changed(base=before, head=self.commit()), want)
                (self.root / f"web/src/{form}.test.ts").unlink()
                self.commit()

    def test_reads_from_helper_module_and_imports_outside_web_build(self):
        sources = {
            "web/src/test-utils/files.ts": 'import { readFileSync } from "fs";\n'
                                           'export const spec = () => readFileSync("../report/testdata/shown.json");\n',
            "web/src/live/example.test.ts": 'import example from "../../../docs/examples/run.json";\n',
            # 비동기 읽기는 fs 모듈 import로만 드러난다.
            "web/src/live/async.test.ts": 'import { readFile } from "node:fs/promises";\n'
                                          'await readFile("../docs/contracts/states.md", "utf8");\n',
        }
        for source, path in (("web/src/test-utils/files.ts", "report/testdata/shown.json"),
                             ("web/src/live/example.test.ts", "docs/examples/run.json"),
                             ("web/src/live/async.test.ts", "docs/contracts/states.md")):
            with self.subTest(source=source):
                self.write(source, sources[source])
                self.write(path, "{}\n")
                before = self.commit()
                self.write(path, '{"changed": true}\n')
                self.assertTrue(self.changed(base=before, head=self.commit()))

    def test_path_constants_in_modules_without_fs_build(self):
        # 경로만 만드는 모듈(fs를 부르지 않음)의 조각도 따라간다. 읽기는 그 상수를 가져다 쓰는 시험 쪽에서 한다.
        for anchor in ('resolve(process.cwd(), "../server")', 'join(__dirname, "../../../server")',
                       'new URL("../../../server", import.meta.url).pathname'):
            with self.subTest(anchor=anchor):
                self.write("web/src/test-utils/paths.ts", f"export const SERVER = {anchor};\n")
                self.write("server/candidate_verification_http.go", "before\n")
                before = self.commit()
                self.write("server/candidate_verification_http.go", "after\n")
                self.assertTrue(self.changed(base=before, head=self.commit()))

    def test_vite_query_imports_read_the_file(self):
        # Vite는 "?raw"·"?url" 꼬리 붙은 import로 파일을 읽는다. 그 파일에 fs 접근이 없어도 따라간다.
        for suffix in ("?raw", "?url", "?raw#section", "#section"):
            with self.subTest(suffix=suffix):
                self.write("web/src/live/raw.test.ts",
                           f'import src from "../../../server/candidate_verification_http.go{suffix}";\n')
                self.write("server/candidate_verification_http.go", "before\n")
                before = self.commit()
                self.write("server/candidate_verification_http.go", "after\n")
                self.assertTrue(self.changed(base=before, head=self.commit()))

    def test_import_meta_glob_follows_directory(self):
        self.write("web/src/live/glob.test.ts",
                   'const files = import.meta.glob("../../../server/*.go", { query: "?raw", eager: true });\n')
        for path, want in (("server/candidate_session_http.go", True), ("server/candidate_session_http_test.go", False)):
            with self.subTest(path=path):
                self.write(path, "before\n")
                before = self.commit()
                self.write(path, "after\n")
                self.assertEqual(self.changed(base=before, head=self.commit()), want)

    def test_deleted_or_renamed_read_file_builds(self):
        self.write("web/src/busy.test.ts",
                   'import { readFileSync } from "node:fs";\n'
                   'readFileSync(resolve(process.cwd(), "../diagnosisprep/start_refusal.go"));\n')
        self.write("diagnosisprep/start_refusal.go", "package diagnosisprep\n")
        before = self.commit()
        self.git("mv", "diagnosisprep/start_refusal.go", "diagnosisprep/refusal.go")
        self.assertTrue(self.changed(base=before, head=self.commit()))

    def test_go_change_not_read_by_web_skips(self):
        # 사유 문자열을 바꾸더라도 웹 시험이 읽지 않는 파일이면 웹 시험 결과가 바뀌지 않는다.
        self.write("web/src/workbench/__tests__/candidate-verification.test.tsx", self.CANDIDATE_TEST)
        # 파일을 읽지 않는 웹 소스의 낱말은 경로로 보지 않는다.
        self.write("web/src/live/labels.ts", 'export const label = { e2proxy: "e2proxy" };\n')
        self.write("e2proxy/diagnostic.go", 'const reason = "request_path_missing"\n')
        self.write("server/candidate_verification_http_test.go", "package server\n")
        before = self.commit()
        self.write("e2proxy/diagnostic.go", 'const reason = "request_path_absent"\n')
        self.write("server/candidate_verification_http_test.go", "package server // changed\n")
        self.assertFalse(self.changed(base=before, head=self.commit()))

    def test_web_source_listing_error_runs_validation(self):
        self.write("server/example.go")
        head = self.commit()
        run = subprocess.run

        def fail_listing(args, *rest, **kwargs):
            if args[:2] == ["git", "ls-tree"]:
                return subprocess.CompletedProcess(args, 128, stdout=b"")
            return run(args, *rest, cwd=self.root, **kwargs)

        with mock.patch.object(gate.subprocess, "run", side_effect=fail_listing):
            self.assertTrue(gate.web_changed(self.base, head))


TEXT_FILE = re.compile(rb"\.(?:go|json|md|sql|ya?ml|txt|csv|html|css|svg)$")


def unfollowed_reads(root, head):
    """파일을 읽는 웹 소스의 경로 모양 문자열 가운데 웹 안에도 없고 게이트가 따라가지도 못하는 것."""
    run = subprocess.run

    def in_repo(*args, **kwargs):
        return run(*args, cwd=root, **kwargs)

    with mock.patch.object(gate.subprocess, "run", side_effect=in_repo):
        sources = gate.web_sources(head)
    assert sources is not None
    prefixes = gate.web_read_prefixes(sources)
    tree = set(subprocess.check_output(["git", "ls-tree", "-r", "-z", "--name-only", head], cwd=root).split(b"\0"))
    directories = set()
    for path in tree:
        parts = path.split(b"/")
        directories.update(b"/".join(parts[:i]) for i in range(1, len(parts)))
    readers, missing = 0, []
    for name, text in sources.items():
        if not gate.WEB_FILE_ACCESS.search(text):
            continue
        readers += 1
        local = [d for d in gate.path_fragments(text) if d in directories]
        for match in gate.STRING_LITERAL.finditer(text):
            literal, template = match.group(1) or match.group(2), match.group(3)
            candidates = [literal or b""]
            if template is not None:
                # 템플릿은 보간을 뺀 조각마다 본다. 구멍 뒤 조각의 앞 /는 경로 이음이다(`${root}/../server/x.go`).
                parts = gate.TEMPLATE_HOLE.split(template)
                candidates = [parts[0]] + [part.lstrip(b"/") for part in parts[1:]]
            for literal in candidates:
                missing.extend(unfollowed_literal(name, literal, tree, directories, local, prefixes))
    return readers, missing


def unfollowed_literal(name, literal, tree, directories, local, prefixes):
    """경로 모양 문자열 하나가 웹 안에도 없고 게이트가 따라가지도 못하면 그 표시를 낸다."""
    # 접미 패턴(".go", "_test.go")·URL 경로는 파일 경로가 아니다.
    if not TEXT_FILE.search(literal) or literal.startswith((b"/", b".", b"_")) and not literal.startswith((b"./", b"../")):
        return
    fragment = next(gate.path_fragments(b'"' + literal + b'"'), None)
    if fragment is None:
        return
    beside = posixpath.normpath(posixpath.join(posixpath.dirname(name.decode()), literal.decode())).encode()
    inside = beside in tree or b"web/" + fragment in tree
    # glob 패턴은 디렉터리 조각이 된다(그 아래 전부를 따라감).
    followed = gate.read_by_web(fragment, prefixes) and (
        fragment in tree or fragment in directories or any(d + b"/" + fragment in tree for d in local))
    if not inside and not followed:
        yield f"{name.decode()}: {literal.decode()}"


class UnfollowedReadGuardTests(unittest.TestCase):
    """가드가 게이트가 못 따라가는 읽기를 실제로 잡는지 본다."""

    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(prefix="web-gate-guard-")
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        for args in (("init", "-q"), ("config", "user.name", "CI fixture"), ("config", "user.email", "ci@example.invalid")):
            subprocess.check_call(["git", *args], cwd=self.root)

    def head_with(self, files):
        for path, text in files.items():
            target = self.root / path
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_text(text)
        subprocess.check_call(["git", "add", "-A"], cwd=self.root)
        subprocess.check_call(["git", "-c", "commit.gpgsign=false", "commit", "-qm", "fixture"], cwd=self.root)
        return subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=self.root).decode().strip()

    def test_followed_reads_pass_and_computed_directory_fails(self):
        followed = 'import { readFileSync } from "node:fs";\n' \
                   'readFileSync(join(process.cwd(), "..", "server", "closure.go"));\n' \
                   'readFileSync(join(__dirname, "../app.module.css"));\n'
        head = self.head_with({"web/src/a.test.ts": followed, "web/app.module.css": "", "server/closure.go": ""})
        self.assertEqual(unfollowed_reads(self.root, head), (1, []))
        globbed = 'const files = import.meta.glob("../../server/*.go");\n'
        head = self.head_with({"web/src/g.test.ts": globbed})
        self.assertEqual(unfollowed_reads(self.root, head), (2, []))
        (self.root / "web/src/g.test.ts").unlink()
        # 디렉터리 이름을 문자열로 두지 않고 만들면 게이트가 못 따라간다: 가드가 실패를 알린다.
        computed = 'import { readFileSync } from "node:fs";\n' \
                   'readFileSync(join(process.cwd(), "..", ["ser", "ver"].join(""), "closure.go"));\n'
        head = self.head_with({"web/src/a.test.ts": computed})
        self.assertEqual(unfollowed_reads(self.root, head), (1, ["web/src/a.test.ts: closure.go"]))
        # 템플릿도 보간을 뺀 조각마다 본다: 보간 뒤 경로를 따라가면 통과, 디렉터리를 보간으로 만들면 실패.
        hole = 'import { readFileSync } from "node:fs";\nconst root = process.cwd();\n' \
               'readFileSync(`${root}/../server/closure.go`, "utf8");\n'
        head = self.head_with({"web/src/a.test.ts": hole})
        self.assertEqual(unfollowed_reads(self.root, head), (1, []))
        computed_hole = 'import { readFileSync } from "node:fs";\nconst root = process.cwd();\n' \
                        'readFileSync(`${root}/../${dir}/closure.go`, "utf8");\n'
        head = self.head_with({"web/src/a.test.ts": computed_hole})
        self.assertEqual(unfollowed_reads(self.root, head), (1, ["web/src/a.test.ts: closure.go"]))


class RepositoryWebReadsTests(unittest.TestCase):
    """이 저장소의 웹 소스가 읽는 웹 밖 파일을 게이트가 모두 따라가는지 본다. 새 읽기 모양을 못 따라가면 여기서 실패한다."""

    def test_every_path_literal_in_file_reading_web_source_is_followed(self):
        root = Path(__file__).resolve().parents[2]
        try:
            head = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=root).decode().strip()
        except (subprocess.CalledProcessError, FileNotFoundError):
            self.skipTest("저장소 기록이 없는 사본")
        readers, missing = unfollowed_reads(root, head)
        self.assertGreater(readers, 0)
        self.assertEqual(missing, [], "웹 소스가 읽는 경로를 web-changed.py가 따라가지 못합니다. 읽기 모양을 게이트에 더하세요.")

if __name__ == "__main__":
    unittest.main()
