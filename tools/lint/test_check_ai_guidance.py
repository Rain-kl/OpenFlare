import importlib.util
import json
import sys
import tempfile
import unittest
from pathlib import Path


MODULE_PATH = Path(__file__).with_name("check_ai_guidance.py")
SPEC = importlib.util.spec_from_file_location("check_ai_guidance", MODULE_PATH)
MODULE = importlib.util.module_from_spec(SPEC)
assert SPEC.loader is not None
sys.modules[SPEC.name] = MODULE
SPEC.loader.exec_module(MODULE)


class AIGuidanceAuditTest(unittest.TestCase):
    def test_frontmatter_requires_name_and_description(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            skill = root / ".agents" / "skills" / "demo" / "SKILL.md"
            skill.parent.mkdir(parents=True)
            skill.write_text("---\nname: demo\n---\n# Demo\n", encoding="utf-8")
            issues = MODULE.check_frontmatter([skill], root)
            self.assertTrue(any(issue.rule == "guidance-frontmatter" and "description" in issue.message for issue in issues))

    def test_missing_relative_link_is_reported(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            document = root / ".agents" / "guide.md"
            document.parent.mkdir(parents=True)
            document.write_text("[missing](./does-not-exist.md)\n", encoding="utf-8")
            issues = MODULE.check_links([document], root)
            self.assertEqual(len(issues), 1)
            self.assertIn("does-not-exist", issues[0].message)

    def test_active_contract_identifier_is_reported(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            path = root / "internal" / "apps" / "demo.go"
            path.parent.mkdir(parents=True)
            path.write_text('const field = "openresty_status"\n', encoding="utf-8")
            issues = MODULE.check_contract_identifiers(root)
            self.assertEqual(len(issues), 1)
            self.assertEqual(issues[0].rule, "contract-role-names")

    def test_config_change_requires_example_change(self):
        issues = MODULE.check_config_examples({"config.yaml"})
        self.assertEqual(len(issues), 1)
        self.assertIn("config.example.yaml", issues[0].message)
        self.assertEqual(MODULE.check_config_examples({"config.yaml", "config.example.yaml"}), [])

    def test_policy_is_structured(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "policy.json"
            path.write_text(json.dumps({"schemaVersion": 1, "checks": [], "contextOnly": []}), encoding="utf-8")
            self.assertEqual(MODULE.load_policy(path)["schemaVersion"], 1)


if __name__ == "__main__":
    unittest.main()
