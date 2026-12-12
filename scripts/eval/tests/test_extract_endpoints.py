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


SERVER_TS = """import erasure from './routes/erasure'
import logger from './lib/logger'
const helper = require('./lib/helper')
app.get(['/.well-known/info.txt', "/info.txt"], verify.x())
app.post([`/multi/:id`], h.m)
app.use('/files', listingGuard, serveIndex('files', { icons: true }))
app.use('/files/:file', fileServer())
app.use('/assets', express.static('dist/assets'))
app.use('/vendor', serveStatic('vendor'))
app.use('/api/Things/:id', security.isAuthorized())
app.use('/erase', erasure)
app.use(express.static('dist'))
// app.use('/commented', serveIndex('x'))
"""

ERASURE_TS = """const router = express.Router()
router.get('/', async (req: Request, res: Response) => {})
router.post('/', async (req: Request, res: Response) => {})
export default router
"""


class TestExpressJuiceShopShapes(unittest.TestCase):
    """2026-12-12(감독 D-66 (가)): 경로 배열, TS import 라우터, 이름 정해진 정적 미들웨어만. 앱이 만든 파일 처리기는 안 읽는다."""

    def _server(self, js_too=False):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        root = Path(tmp.name)
        (root / "routes").mkdir()
        (root / "lib").mkdir()
        (root / "server.ts").write_text(SERVER_TS)
        (root / "routes" / "erasure.ts").write_text(ERASURE_TS)
        if js_too:
            (root / "routes" / "erasure.js").write_text("router.get('/from-js', h)\n")
        return root

    def test_arrays_imports_and_named_static_middleware(self):
        endpoints, files = ep.express_endpoints(self._server() / "server.ts")
        got = sorted((e["method"], e["path"]) for e in endpoints)
        self.assertEqual(got, [("GET", "/.well-known/info.txt"), ("GET", "/assets/{file}"), ("GET", "/erase"), ("GET", "/files"),
                               ("GET", "/info.txt"), ("GET", "/vendor/{file}"), ("POST", "/erase"), ("POST", "/multi/{id}")])
        # 경로 없는 express.static·앱이 만든 파일 처리기·인가 미들웨어·가져왔지만 붙이지 않은 모듈은 엔드포인트가 아니다.
        self.assertNotIn(("GET", "/files/{file}"), got)
        self.assertEqual(files, ["server.ts", "routes/erasure.ts"])

    def test_js_router_is_preferred_over_ts(self):
        endpoints, files = ep.express_endpoints(self._server(js_too=True) / "server.ts")
        self.assertIn(("GET", "/erase/from-js"), [(e["method"], e["path"]) for e in endpoints])
        self.assertEqual(files, ["server.ts", "routes/erasure.js"])

    def test_missing_imported_router_is_an_error(self):
        root = self._server()
        (root / "routes" / "erasure.ts").unlink()
        with self.assertRaises(ep.ExtractError):
            ep.express_endpoints(root / "server.ts")

    def test_build_hashes_files_in_subfolders(self):
        root = self._server()
        out = root / "endpoints.json"
        self.assertEqual(ep.main(["express", str(root / "server.ts"), "--target", "T", "--origin", "o", "--out", str(out)]), 0)
        doc = json.loads(out.read_text())
        self.assertEqual([f["name"] for f in doc["source"]["files"]], ["server.ts", "routes/erasure.ts"])
        self.assertEqual(doc["source"]["files"][1]["sha256"], ep._sha256(root / "routes" / "erasure.ts"))


JAVA_AUTH = """package x;
// @GetMapping("/commented-out")
@RestController
@RequestMapping("/identity/api/auth")
public class AuthController {
  /* api @GetMapping("/in-block-comment") public X y() */
  @PostMapping("/login")
  public ResponseEntity<?> login() {}
  @GetMapping(value = "/jwks.json", produces = "application/json")
  public ResponseEntity<?> jwks() {}
  @DeleteMapping("/users/{id}")
  public ResponseEntity<?> remove() {}
}
"""
JAVA_USER = """@RestController
@RequestMapping("/identity/api")
public class UserController {
  @PostMapping("v2/user/verify")   // 앞 `/` 없는 경로: Spring이 `/`를 넣어 잇는다
  public ResponseEntity<?> verify() {}
  @GetMapping
  public ResponseEntity<?> root() {}
  @PutMapping()
  public ResponseEntity<?> replace() {}
}
"""
GO_ROUTES = """package router
func (server *Server) InitializeRoutes() *mux.Router {
	// server.Router.HandleFunc("/old", h).Methods("GET")
	server.Router.HandleFunc("/community/api/v2/posts/{postID}", wrap(auth(controller.Get, server.DB))).Methods("GET", "OPTIONS")
	server.Router.HandleFunc("/community/api/v2/posts", wrap(
		auth(controller.Add, server.DB))).Methods("POST", "OPTIONS")
	server.Router.HandleFunc("/community/home", wrap(controller.Home)).Methods("GET")
	return server.Router
}
"""
DJ_ROOT = '''"""문서 줄: path('blog/', include('blog.urls'))"""
from django.contrib import admin
from django.urls import path, include
urlpatterns = [
    path("shop/admin/", admin.site.urls),
    path("shop/health/", include("health_check.urls")),
    # path("shop/old/", include("app.old.urls")),
    path("shop/", include("app.urls")),
]
'''
DJ_APP = '''from django.urls import include, re_path, path
from app import views as app_views
urlpatterns = [
    re_path(r"^orders/(?P<order_id>\\d+)$", app_views.OrderView.as_view()),
    re_path(
        r"orders$",
        app_views.OrderView.as_view(),
    ),
    path("items/<int:item_id>/notes", app_views.NoteView.as_view()),
    re_path(r"ping$", app_views.ping),
    path("mech/", include("app.mech.urls")),
]
'''
DJ_APP_VIEWS = '''class OrderView(APIView):
    """def delete(self): 문서 줄은 메서드가 아니다"""
    def get(self, request, order_id=None):
        def post(inner):  # 안쪽 함수는 HTTP 메서드가 아니다
            return inner
        return post
    def put(self, request, order_id=None):
        pass
    def helper(self):
        pass
class NoteView(APIView):
    def post(self, request, item_id):
        pass
def ping(request):
    pass
'''
DJ_MECH = '''from django.urls import re_path
from . import views
urlpatterns = [re_path(r"$", views.MechView.as_view())]
'''
DJ_MECH_VIEWS = '''class MechView(APIView):
    def get(self, request):
        pass
'''
NGINX = """server {
  # location /commented { proxy_pass http://x/y; }
  location /identity/ {
    proxy_set_header Host $host;
    proxy_pass  ${HTTP_PROTOCOL}://${IDENTITY_SERVICE};
  }
  location /.well-known/keys.json {
    proxy_pass ${HTTP_PROTOCOL}://${IDENTITY_SERVICE}/identity/api/auth/jwks.json;
  }
  location /mailhog/ {
    proxy_pass  http://${MAILHOG_WEB_SERVICE}/;
  }
  location /legacy/ {
    proxy_pass  http://old-service/v1/;
  }
  location /health {
    return 200;
  }
}
"""


def pairs(endpoints):
    return sorted((e["method"], e["path"]) for e in endpoints)


class TestSpring(unittest.TestCase):
    def _folder(self, **files):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        for name, text in files.items():
            (Path(tmp.name) / f"{name}.java").write_text(text)
        return Path(tmp.name)

    def test_class_prefix_joins_method_paths_and_skips_comments(self):
        endpoints, files = ep.spring_endpoints(self._folder(AuthController=JAVA_AUTH, UserController=JAVA_USER))
        self.assertEqual(pairs(endpoints), [
            ("DELETE", "/identity/api/auth/users/{id}"), ("GET", "/identity/api"), ("GET", "/identity/api/auth/jwks.json"),
            ("POST", "/identity/api/auth/login"), ("POST", "/identity/api/v2/user/verify"), ("PUT", "/identity/api")])
        self.assertEqual(files, ["AuthController.java", "UserController.java"])

    def test_method_level_request_mapping_is_refused_not_guessed(self):
        body = JAVA_AUTH.replace('@PostMapping("/login")', '@RequestMapping(value = "/login", method = RequestMethod.POST)')
        with self.assertRaises(ep.ExtractError) as caught:
            ep.spring_endpoints(self._folder(AuthController=body))
        self.assertEqual(str(caught.exception), "spring_mapping_unsupported")
        with self.assertRaises(ep.ExtractError):
            ep.spring_endpoints(self._folder())


class TestGorilla(unittest.TestCase):
    def _routes(self, text):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        path = Path(tmp.name) / "routes.go"
        path.write_text(text)
        return path

    def test_paths_and_every_declared_method(self):
        self.assertEqual(pairs(ep.gorilla_endpoints(self._routes(GO_ROUTES))), [
            ("GET", "/community/api/v2/posts/{postID}"), ("GET", "/community/home"), ("OPTIONS", "/community/api/v2/posts"),
            ("OPTIONS", "/community/api/v2/posts/{postID}"), ("POST", "/community/api/v2/posts")])

    def test_route_without_methods_is_refused(self):
        # 마지막 라우트든 가운데 라우트든, 뒤 라우트의 메서드를 끌어다 쓰지 않는다.
        for old in ('wrap(controller.Home)).Methods("GET")', 'auth(controller.Add, server.DB))).Methods("POST", "OPTIONS")'):
            text = GO_ROUTES.replace(old, old.split(".Methods(")[0])
            self.assertNotEqual(text, GO_ROUTES)
            with self.subTest(old=old), self.assertRaises(ep.ExtractError) as caught:
                ep.gorilla_endpoints(self._routes(text))
            self.assertEqual(str(caught.exception), "gorilla_methods_missing")


class TestDjango(unittest.TestCase):
    def _project(self, app_urls=DJ_APP, app_views=DJ_APP_VIEWS, mech_views=DJ_MECH_VIEWS):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        root = Path(tmp.name)
        for rel, text in (("site/urls.py", DJ_ROOT), ("app/urls.py", app_urls), ("app/views.py", app_views),
                          ("app/mech/urls.py", DJ_MECH), ("app/mech/views.py", mech_views)):
            (root / rel).parent.mkdir(parents=True, exist_ok=True)
            (root / rel).write_text(text)
        return root

    def test_includes_class_views_groups_and_converters(self):
        root = self._project()
        endpoints, files, skipped = ep.django_endpoints(root / "site/urls.py", root)
        self.assertEqual(pairs(endpoints), [
            ("GET", "/shop/mech/"), ("GET", "/shop/orders"), ("GET", "/shop/orders/{order_id}"),
            ("POST", "/shop/items/{item_id}/notes"), ("PUT", "/shop/orders"), ("PUT", "/shop/orders/{order_id}")])
        self.assertEqual(files, ["site/urls.py", "app/urls.py", "app/views.py", "app/mech/urls.py", "app/mech/views.py"])
        # 프로젝트 밖 모듈·관리 화면·함수 뷰는 건너뛰고 적어 둔다(주석 처리된 줄은 세지 않는다).
        self.assertEqual(skipped, ["view:shop/admin/", "include:health_check.urls", "view:shop/ping$"])

    def test_unknown_view_class_and_unsupported_pattern_are_refused(self):
        root = self._project(app_views=DJ_APP_VIEWS.replace("class NoteView", "class OtherView"))
        with self.assertRaises(ep.ExtractError) as caught:
            ep.django_endpoints(root / "site/urls.py", root)
        self.assertEqual(str(caught.exception), "django_view_missing")
        root = self._project(app_urls=DJ_APP.replace('r"orders$"', 'r"orders/(\\\\d+)$"'))
        with self.assertRaises(ep.ExtractError) as caught:
            ep.django_endpoints(root / "site/urls.py", root)
        self.assertEqual(str(caught.exception), "django_pattern_unsupported")

    def test_view_class_without_http_methods_or_in_two_modules_is_refused(self):
        root = self._project(app_views=DJ_APP_VIEWS.replace("    def post(self, request, item_id):", "    def other(self, request, item_id):"))
        with self.assertRaises(ep.ExtractError) as caught:
            ep.django_endpoints(root / "site/urls.py", root)
        self.assertEqual(str(caught.exception), "django_view_methods_missing")
        # 같은 폴더 views.py에 없고 다른 두 모듈에 같은 이름이 있으면 고르지 않는다.
        root = self._project(app_views=DJ_APP_VIEWS.replace("class NoteView", "class Moved"),
                             mech_views=DJ_MECH_VIEWS + "class NoteView(APIView):\n    def get(self, request):\n        pass\n")
        (root / "other").mkdir()
        (root / "other/views.py").write_text("class NoteView(APIView):\n    def get(self, request):\n        pass\n")
        with self.assertRaises(ep.ExtractError) as caught:
            ep.django_endpoints(root / "site/urls.py", root)
        self.assertEqual(str(caught.exception), "django_view_ambiguous")


class TestNginxAndMerge(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)

    def part(self, kind, endpoints, aliases=None):
        doc = {"format": ep.FORMAT, "target": "T", "source": {"kind": kind, "origin": f"o-{kind}", "files": [{"name": "f", "sha256": "a" * 64}]},
               "endpoints": [{"method": m, "path": p} for m, p in endpoints]}
        return doc | ({"aliases": aliases} if aliases else {})

    def test_only_exact_locations_that_change_the_path_are_aliases(self):
        conf = self.root / "nginx.conf.template"
        conf.write_text(NGINX)
        self.assertEqual(ep.nginx_aliases(conf), [{"path": "/.well-known/keys.json", "upstream_path": "/identity/api/auth/jwks.json"}])

    def test_merge_keeps_sources_per_endpoint_and_first_spelling(self):
        doc = ep.merge([self.part("openapi", [("GET", "/a/{id}"), ("POST", "/b")]),
                        self.part("gorilla", [("GET", "/a/{postID}"), ("OPTIONS", "/a/{postID}"), ("GET", "/c")]),
                        self.part("nginx", [], [{"path": "/alias", "upstream_path": "/a/{x}"}])], "T", ("options",))
        self.assertEqual([(e["method"], e["path"], e["sources"]) for e in doc["endpoints"]], [
            ("GET", "/a/{id}", ["openapi", "gorilla"]), ("GET", "/alias", ["nginx"]), ("POST", "/b", ["openapi"]),
            ("GET", "/c", ["gorilla"])])
        self.assertEqual(doc["source"]["kind"], "merged")
        self.assertEqual(doc["source"]["excluded_methods"], ["OPTIONS"])
        self.assertEqual([(p["kind"], p["endpoints"]) for p in doc["source"]["parts"]], [("openapi", 2), ("gorilla", 2), ("nginx", 1)])
        self.assertEqual([f["name"] for f in doc["source"]["files"]], ["openapi:f", "gorilla:f", "nginx:f"])
        # load()는 합친 목록도 (메서드, 경로)로 읽는다.
        out = self.root / "merged.json"
        out.write_text(json.dumps(doc))
        self.assertEqual(ep.load(out), [("GET", "/a/{id}"), ("GET", "/alias"), ("POST", "/b"), ("GET", "/c")])

    def test_merge_refuses_alias_without_upstream_duplicate_kinds_and_bad_parts(self):
        with self.assertRaises(ep.ExtractError) as caught:
            ep.merge([self.part("openapi", [("GET", "/a")]), self.part("nginx", [], [{"path": "/x", "upstream_path": "/nowhere"}])], "T")
        self.assertEqual(str(caught.exception), "alias_upstream_missing")
        for parts in ([self.part("openapi", []), self.part("openapi", [])], [], [{"format": "other", "endpoints": []}]):
            with self.assertRaises(ep.ExtractError):
                ep.merge(parts, "T")

    def test_merge_refuses_parts_of_another_target(self):
        # 다른 대상의 부분 결과가 섞이면 그 경로가 분모와 집계를 바꾼다(#1176 리뷰). 하나라도 대상이 다르면 멈춘다.
        ours = self.part("openapi", [("GET", "/ours-only")])
        other = self.part("express", [("GET", "/other-only")]) | {"target": "Other"}
        for parts, target in (([ours, other], "T"), ([ours], "Other"), ([ours | {"target": None}], "T"), ([ours], ""),
                              ([ours | {"target": ""}], "")):
            with self.subTest(target=target), self.assertRaises(ep.ExtractError) as caught:
                ep.merge(parts, target)
            self.assertEqual(str(caught.exception), "merge_target_mismatch")
        self.assertEqual([e["path"] for e in ep.merge([ours], "T")["endpoints"]], ["/ours-only"])

    def test_cli_merge_refuses_parts_of_another_target(self):
        (self.root / "routes.go").write_text(GO_ROUTES)
        (self.root / "nginx.conf").write_text(NGINX)
        go, ng, out = self.root / "go.json", self.root / "ng.json", self.root / "all.json"
        self.assertEqual(ep.main(["gorilla", str(self.root / "routes.go"), "--target", "T", "--origin", "o", "--out", str(go)]), 0)
        self.assertEqual(ep.main(["nginx", str(self.root / "nginx.conf"), "--target", "Other", "--origin", "o", "--out", str(ng)]), 0)
        for sources, target in (([go, ng], "T"), ([go], "Other")):
            with self.subTest(target=target):
                self.assertEqual(ep.main(["merge", *map(str, sources), "--target", target, "--exclude-method", "OPTIONS", "--out", str(out)]), 2)
                self.assertFalse(out.exists())

    def test_cli_builds_parts_and_merges_them(self):
        (self.root / "routes.go").write_text(GO_ROUTES)
        (self.root / "nginx.conf").write_text(NGINX)
        go, ng, out = self.root / "go.json", self.root / "ng.json", self.root / "all.json"
        self.assertEqual(ep.main(["gorilla", str(self.root / "routes.go"), "--target", "T", "--origin", "o", "--out", str(go)]), 0)
        self.assertEqual(ep.main(["nginx", str(self.root / "nginx.conf"), "--target", "T", "--origin", "o", "--out", str(ng)]), 0)
        # 별칭이 넘겨받는 경로가 합친 목록에 없으면 멈춘다(추측해 넣지 않는다).
        self.assertEqual(ep.main(["merge", str(go), str(ng), "--target", "T", "--out", str(out)]), 2)
        self.assertFalse(out.exists())
        self.assertEqual(ep.main(["merge", str(go), "--target", "T", "--exclude-method", "OPTIONS", "--out", str(out)]), 0)
        self.assertEqual(ep.load(out), [("POST", "/community/api/v2/posts"), ("GET", "/community/api/v2/posts/{postID}"), ("GET", "/community/home")])
        # 한 종류 뽑기에 merge 전용 인자를 주거나, django에 프로젝트 폴더가 없으면 거부한다.
        self.assertEqual(ep.main(["gorilla", str(self.root / "routes.go"), "--target", "T", "--origin", "o", "--exclude-method", "GET",
                                  "--out", str(self.root / "x.json")]), 2)
        self.assertEqual(ep.main(["django", str(self.root / "routes.go"), "--target", "T", "--origin", "o", "--out", str(self.root / "y.json")]), 2)


if __name__ == "__main__":
    unittest.main()
