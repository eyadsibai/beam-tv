"""beam web's page (core/internal/web/web.html): what its JavaScript does with a link, and with the
lists as the status comes in. What the server does is in tests/contract/test_beam_web.py."""
import json
import os
import pathlib
import shutil
import subprocess
import unittest

os.environ["BEAM_NO_DISCOVERY"] = "1"  # (as every test: nothing looks for devices on the LAN)
ROOT = pathlib.Path(__file__).resolve().parents[1]
PAGE = (ROOT / "core" / "internal" / "web" / "web.html").read_text(encoding="utf-8")


@unittest.skipUnless(shutil.which("node"), "needs node")
class PageTests(unittest.TestCase):
    def test_the_page_plays_a_link_from_either_button(self):
        page = PAGE
        search = page[page.index("async function search()"):]
        self.assertIn("if (isLink(q)) { castLink(); return; }", search[:search.index("\n}")])
        self.assertIn('const isLink = (t) => linkKind(t) !== "";', page)
        type_text = page[page.index("async function typeText("):]
        self.assertIn("if (isLink(text)) { castLink(); return; }", type_text[:type_text.index("\n}")])
        # The Type button hides for a link; the toasts follow what the link does on this TV
        self.assertIn("$(\"do-type\").hidden = !canType || link;", page)
        # Search on TV hides for a link too, and plays one if it gets it
        self.assertIn("$(\"do-tvsearch\").hidden = !canTvSearch || link;", page)
        tv_search = page[page.index("async function searchOnTv()"):]
        self.assertIn("if (isLink(q)) { castLink(); return; }", tv_search[:tv_search.index("\n}")])
        cast_link = page[page.index("async function castLink()"):]
        cast_link = cast_link[:cast_link.index("\n}")]
        self.assertIn('if (linkKind(url) !== "youtubeNoVideo") toast(', cast_link)
        self.assertIn("opensApp(url)", cast_link)

    def test_lists_are_rebuilt_only_when_they_change(self):
        page = PAGE
        render = page[page.index("function render"):page.index("async function poll")]
        self.assertNotIn("replaceChildren", render)   # the lists go through rebuild
        start = page.index("const built = {};")
        code = page[start:page.index("function render", start)]
        script = code + """
const box = { n: 0, replaceChildren(...k) { this.n++; this.kids = k; } };
const $ = () => box;
const make = (t) => t.id;
rebuild("tvs", [{id: "a", current: true}, {id: "b"}], (t) => [t.id, !!t.current], make);
rebuild("tvs", [{id: "a", current: true}, {id: "b"}], (t) => [t.id, !!t.current], make);
const same = box.n;
rebuild("tvs", [{id: "a"}, {id: "b", current: true}], (t) => [t.id, !!t.current], make);
console.log(JSON.stringify([same, box.n, box.kids]));
"""
        out = subprocess.run(["node", "-e", script], capture_output=True, text=True, check=True).stdout
        self.assertEqual(json.loads(out), [1, 2, ["a", "b"]])


if __name__ == "__main__":
    unittest.main()
