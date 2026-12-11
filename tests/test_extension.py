"""The Send to TV browser extension (extension/): a manifest with only the permissions it needs,
files that are all there, and the pairing and bookmarklet code in common.js (with Node)."""
import json
import os
import pathlib
import re
import shutil
import subprocess
import unittest
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN

ROOT = pathlib.Path(__file__).resolve().parents[1]
EXT = ROOT / "extension"


class ManifestTests(unittest.TestCase):
    def setUp(self):
        self.m = json.loads((EXT / "manifest.json").read_text())

    def test_manifest_v3_for_chromium_and_firefox(self):
        m = self.m
        self.assertEqual(m["manifest_version"], 3)
        self.assertRegex(m["version"], r"^\d+(\.\d+){0,3}$")
        # Chromium runs the service worker, Firefox the background script: the same file
        self.assertEqual(m["background"], {"service_worker": "background.js", "scripts": ["background.js"],
                                           "type": "module"})
        gecko = m["browser_specific_settings"]["gecko"]
        self.assertRegex(gecko["id"], r"^[\w.-]+@[\w.-]+$")
        self.assertEqual(gecko["data_collection_permissions"], {"required": ["none"]})

    def test_only_the_permissions_it_needs(self):
        self.assertEqual(sorted(self.m["permissions"]), ["activeTab", "contextMenus", "scripting", "storage"])
        # No host permissions: beam web's CORS lets the extension in, so no site access is asked for
        for key in ("host_permissions", "optional_host_permissions", "optional_permissions",
                    "content_scripts", "externally_connectable", "web_accessible_resources"):
            self.assertNotIn(key, self.m)
        # Only its own scripts run: no remote code, no eval
        self.assertEqual(self.m["content_security_policy"], {"extension_pages": "script-src 'self'; object-src 'none'"})

    def test_every_file_it_names_is_there(self):
        m = self.m
        files = [m["background"]["service_worker"], *m["background"]["scripts"], m["action"]["default_popup"],
                 m["options_ui"]["page"], *m["icons"].values(), *m["action"]["default_icon"].values()]
        for f in files:
            with self.subTest(f=f):
                self.assertTrue((EXT / f).is_file())
        for size, f in m["icons"].items():
            data = (EXT / f).read_bytes()
            self.assertEqual(data[:8], b"\x89PNG\r\n\x1a\n")
            self.assertEqual(int.from_bytes(data[16:20], "big"), int(size))   # the PNG's width

    def test_pages_load_only_local_scripts(self):
        for page in EXT.glob("*.html"):
            html = page.read_text()
            with self.subTest(page=page.name):
                srcs = re.findall(r"<script[^>]*\bsrc=\"([^\"]+)\"", html)
                self.assertTrue(srcs)
                for src in srcs:
                    self.assertTrue((EXT / src).is_file(), src)
                # Inline scripts would break the extension's CSP
                self.assertNotRegex(html, r"<script(?![^>]*\bsrc=)[^>]*>")
        for js in EXT.glob("*.js"):
            code = js.read_text()
            with self.subTest(js=js.name):
                self.assertNotRegex(code, r"\beval\(|new Function\(|https?://(?!github\.com)[\w.-]+\.(com|net|io)/")
                for imp in re.findall(r"from \"(\./[^\"]+)\"", code):
                    self.assertTrue((EXT / imp).is_file(), imp)


@unittest.skipUnless(shutil.which("node"), "needs node")
class CommonJsTests(unittest.TestCase):
    def node(self, script):
        """Runs script as an ES module after importing common.js; returns what it prints, as JSON."""
        code = f"import * as c from {json.dumps((EXT / 'common.js').as_uri())};\n{script}"
        out = subprocess.run(["node", "--input-type=module", "-e", code], capture_output=True, text=True,
                             timeout=30, check=True).stdout
        return json.loads(out)

    def test_syntax(self):
        for js in sorted(EXT.glob("*.js")):
            with self.subTest(js=js.name):
                subprocess.run(["node", "--check", str(js)], check=True, capture_output=True, timeout=30)

    def test_pairing_takes_the_link_or_its_parts(self):
        key = "k" * 32
        got = self.node(f"""
const out = [];
for (const [link, key] of [["http://192.168.1.20:8770/?t={key}", ""], ["  http://192.168.1.20:8770/?t={key}\\n", ""],
                           ["http://192.168.1.20:8770", "{key}"], ["http://[fd00::5]:8770/", " {key} "],
                           ["http://192.168.1.20:8770/", ""], ["192.168.1.20:8770", "{key}"],
                           ["file:///etc/passwd?t={key}", ""], ["http://h:1/?t=short", ""],
                           ["http://h:1/", "bad key with spaces and more"]]) {{
  try {{ out.push(c.parsePairing(link, key)); }} catch (e) {{ out.push("error: " + e.message); }}
}}
console.log(JSON.stringify(out));
""")
        good = {"base": "http://192.168.1.20:8770", "token": key}
        self.assertEqual(got[:3], [good, good, good])
        self.assertEqual(got[3], {"base": "http://[fd00::5]:8770", "token": key})
        self.assertIn("key is missing", got[4])
        for bad in got[5:]:
            self.assertTrue(str(bad).startswith("error: "), bad)

    def test_the_bookmarklet_carries_the_address_but_no_key(self):
        # Made from the paired address alone (the key, after ?t=, is dropped)
        code = self.node('console.log(JSON.stringify(c.bookmarklet("http://192.168.1.20:8770/?t=" + "k".repeat(32))));')
        self.assertTrue(code.startswith("javascript:"))
        self.assertIn('"http://192.168.1.20:8770/send"', code)
        self.assertNotIn("kkkk", code)
        self.assertNotIn("?", code.split("window.open(")[1].split(",")[0])
        # It runs: open() gets /send with the page after the #, never in the query
        opened = self.node(f"""
globalThis.location = {{ href: "https://www.youtube.com/watch?v=aqz-KE-bpKQ&list=x" }};
globalThis.document = {{ querySelector: () => ({{ currentTime: 83.7 }}) }};
let got;
globalThis.window = {{ open: (...a) => {{ got = a; }} }};
eval({json.dumps(code[len("javascript:"):])});
console.log(JSON.stringify(got));
""")
        self.assertEqual(opened[0], "http://192.168.1.20:8770/send#u=" +
                         "https%3A%2F%2Fwww.youtube.com%2Fwatch%3Fv%3Daqz-KE-bpKQ%26list%3Dx&s=83")
        self.assertEqual(opened[1], "beam_send")

    def test_a_right_click_sends_the_link_the_file_or_the_page(self):
        got = self.node("""
console.log(JSON.stringify([
  c.linkFor({linkUrl: "https://example.com/a", pageUrl: "https://p/"}),
  c.linkFor({srcUrl: "https://cdn.example.com/v.mp4", pageUrl: "https://p/"}),
  c.linkFor({srcUrl: "blob:https://www.youtube.com/1", pageUrl: "https://www.youtube.com/watch?v=x"}),
  c.linkFor({srcUrl: "blob:x", frameUrl: "https://embed.example/v", pageUrl: "https://p/"}),
  c.linkFor({linkUrl: "javascript:alert(1)", pageUrl: "https://p/"}),
  c.isWebLink("ftp://x/"), c.isWebLink("https://x/"), c.clock(83), c.clock(3723)]));
""")
        self.assertEqual(got, ["https://example.com/a", "https://cdn.example.com/v.mp4",
                               "https://www.youtube.com/watch?v=x", "https://embed.example/v", "https://p/",
                               False, True, "1:23", "1:02:03"])


if __name__ == "__main__":
    unittest.main()
