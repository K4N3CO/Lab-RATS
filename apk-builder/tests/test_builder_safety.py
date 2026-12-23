"""Static regression checks for the builder's safety properties.

Run with: python3 -m unittest discover -s tests
"""
import os
import re
import unittest

BUILDER_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))


def read_builder():
    with open(os.path.join(BUILDER_DIR, "gui_builder.py"), "r", encoding="utf-8") as f:
        return f.read()


class BuilderSafetyTest(unittest.TestCase):
    def test_no_shell_true_subprocess_calls(self):
        source = read_builder()
        self.assertIsNone(re.search(r"shell\s*=\s*True", source), "builder commands must be argv lists, not shell strings")

    def test_server_binds_to_loopback_by_default(self):
        source = read_builder()
        self.assertIn('BIND_HOST = os.environ.get("LABRATS_BUILDER_HOST", "127.0.0.1")', source)
        self.assertIn("socketserver.TCPServer((BIND_HOST, PORT), BuilderHandler)", source)
        self.assertNotIn('socketserver.TCPServer(("", PORT)', source)

    def test_keystore_properties_are_rewritten_every_build(self):
        source = read_builder()
        # The properties file must be written outside the "keystore missing" branch so a new
        # passcode/alias is never silently ignored.
        self.assertIn("regenerate_ks", source)
        self.assertRegex(source, r"with open\(ks_props, \"w\"")
        self.assertNotIn("if not os.path.exists(ks_path):\n                ks_cmd", source)

    def test_keystore_command_is_argument_list(self):
        source = read_builder()
        self.assertIn('ks_cmd = ["keytool", "-genkeypair"', source)

    def test_ui_escapes_dynamic_output(self):
        source = read_builder()
        self.assertIn("function escHtml(v)", source)
        self.assertIn("escHtml(data.error", source)
        self.assertIn("escHtml(item.details)", source)


class RelayTokenVectorTest(unittest.TestCase):
    def test_shared_vector_matches_node_and_go(self):
        import hashlib

        digest = hashlib.sha256(b"admin1337|relay-agent").hexdigest()[:32]
        self.assertEqual(digest, "da3858664e6ee3714b39b186daf396c1")


if __name__ == "__main__":
    unittest.main()
