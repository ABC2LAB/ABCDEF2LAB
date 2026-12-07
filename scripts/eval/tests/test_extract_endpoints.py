"""엔드포인트 목록 뽑기(OpenAPI·Express). 실제 대상 파일 없이 작은 입력으로 본다."""

from __future__ import annotations

import json
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

import extract_endpoints as ep  # noqa: E402

YAML = """openapi: 3.0.1
servers:
  - url: http://localhost:5000
paths:
  /users/v1:
    get:
      summary: list
      responses:
        '200':
          description: ok
    post:
      requestBody:
        content: {}
      x-flags:
        head:
          enabled: true
  '/users/v1/{username}':
    # 주석 줄
    get:
      parameters:
        - name: username
    delete:
      summary: x
components:
  schemas:
    get:
      type: object
"""

INDEX = """const tutorialRouter = require("./tutorial");
const ErrorHandler = require("./error").errorHandler;
const index = (app, db) => {
    app.get("/", h.welcome);
    app.post('/login', h.login);
    /* 고친 판
     app.get("/benefits", isAdmin, h.b);
     */
    // app.get("/commented", h.c);
    app.get("/allocations/:userId", isLoggedIn, h.a);
    app.use("/tutorial", tutorialRouter);
    app.use(ErrorHandler);
};
"""

TUTORIAL = """const router = express.Router();
router.get("/", (req, res) => res.render("a1"));
for (const page of pages) {
    router.get(`/${page}`, (req, res) => res.render(page));
}
module.exports = router;
"""


class TestOpenAPI(unittest.TestCase):
    def test_yaml_paths_methods_only(self):
        paths, servers = ep.openapi_yaml_paths(YAML)
        self.assertEqual(paths, {"/users/v1": ["GET", "POST"], "/users/v1/{username}": ["GET", "DELETE"]})
        self.assertEqual(servers, ["http://localhost:5000"])

    def test_json_with_server_prefix(self):
        with tempfile.TemporaryDirectory() as tmp:
            spec = Path(tmp) / "s.json"
            spec.write_text(json.dumps({"openapi": "3.0.1", "servers": [{"url": "https://h/api"}],
                                        "paths": {"/a/{id}": {"get": {}, "parameters": []}, "/b": {"put": {}}}}))
            endpoints, meta = ep.openapi_endpoints(spec)
        self.assertEqual(sorted((e["method"], e["path"]) for e in endpoints), [("GET", "/api/a/{id}"), ("PUT", "/api/b")])
        self.assertEqual(meta["kind"], "openapi")

    def test_missing_paths_is_an_error(self):
        with tempfile.TemporaryDirectory() as tmp:
            spec = Path(tmp) / "s.json"
            spec.write_text(json.dumps({"openapi": "3.0.1"}))
            with self.assertRaises(ep.ExtractError):
                ep.openapi_endpoints(spec)


class TestExpress(unittest.TestCase):
    def _routes(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        root = Path(tmp.name)
        (root / "index.js").write_text(INDEX)
        (root / "tutorial.js").write_text(TUTORIAL)
        return root

    def test_routes_comments_params_and_mounts(self):
        endpoints, files = ep.express_endpoints(self._routes() / "index.js")
        got = sorted((e["method"], e["path"]) for e in endpoints)
        self.assertEqual(got, [("GET", "/"), ("GET", "/allocations/{userId}"), ("GET", "/tutorial"), ("GET", "/tutorial/{page}"),
                               ("POST", "/login")])
        self.assertEqual(files, ["index.js", "tutorial.js"])

    def test_missing_router_file_is_an_error(self):
        root = self._routes()
        (root / "tutorial.js").unlink()
        with self.assertRaises(ep.ExtractError):
            ep.express_endpoints(root / "index.js")

    def test_build_records_source_hashes_and_refuses_overwrite(self):
        root = self._routes()
        out = root / "endpoints.json"
        self.assertEqual(ep.main(["express", str(root / "index.js"), "--target", "T", "--origin", "o", "--out", str(out)]), 0)
        doc = json.loads(out.read_text())
        self.assertEqual(doc["format"], ep.FORMAT)
        self.assertEqual([f["name"] for f in doc["source"]["files"]], ["index.js", "tutorial.js"])
        self.assertEqual(len(doc["source"]["files"][0]["sha256"]), 64)
        self.assertEqual(ep.load(out)[0], ("GET", "/"))
        self.assertEqual(ep.main(["express", str(root / "index.js"), "--target", "T", "--origin", "o", "--out", str(out)]), 2)


if __name__ == "__main__":
    unittest.main()
