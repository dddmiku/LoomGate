"""Offline-copy regressions; only generated state in the external work directory."""
import copy
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import tempfile
import unittest
from unittest import mock

spec = importlib.util.spec_from_file_location("copy_migration", Path(__file__).with_name("migrate.py"))
m = importlib.util.module_from_spec(spec)
spec.loader.exec_module(m)


def engine_fixture():
    state = m.legacy_schedule.legacy_schedule_document({})
    task = {"provider_id": "synthetic", "account_id": "account", "key": "reward",
            "period_key": "period", "side_effect": True}
    key = hashlib.sha256(b"synthetic\0account\0reward\0period").hexdigest()
    attempt = "00000000000000000000000000000001"
    binding = hashlib.sha256(("synthetic\0account\0reward\0period\0claim\0" + attempt).encode()).hexdigest()
    state.update(uncertain={key: "claim"}, uncertain_at={key: "2026-12-13T00:00:00Z"},
                 pending_tasks={key: task}, attempts={key: {"attempt": attempt, "stage": "claim", "binding": binding}},
                 completed={"retained-completion": "2026-12-12T00:00:00Z"},
                 deleted_schedules={"legacy-deleted": True},
                 schedule_default_imports={"loomgate-builtin-v4": True},
                 future_field={"preserve": [1, 2]})
    state["schedules"]["legacy-checkin"].update(enabled=True, hours=[7, 19], account_ids=["account"],
                                                timezone="UTC", weekdays=[1, 3])
    state["runs"] = [{"id": "held-run", "provider_id": "synthetic", "task_key": "*",
                      "account_ids": ["account"], "status": "queued", "trigger": "manual",
                      "started_at": "2026-12-12T00:00:00Z", "steps": []}]
    state["work"] = {"held-run": {"tasks": [dict(task, key="before"), dict(task, key="later")],
                                  "next": 1, "status": "skipped"}}
    return state


class CopyStateTests(unittest.TestCase):
    def setUp(self):
        base = Path(os.environ.get("LOOMGATE_TEST_TMP", "D:/LoomGate-work/tmp/migration"
                                   if os.name == "nt" else str(Path(__file__).resolve().parents[3] / "LoomGate-work/tmp/migration")))
        base.mkdir(parents=True, exist_ok=True)
        self.temp = tempfile.TemporaryDirectory(prefix="copy-", dir=base)
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.source, self.dest = self.root / "source", self.root / "destination"
        for name in m.CATEGORIES:
            (self.source / name).mkdir(parents=True)
        self.config = {"auth_dir": "./auths", "api_keys_file": "./data/api_keys.json",
                       "state_file": "./data/state.json", "update": {"enabled": True},
                       "unknown_config": {"preserve": True}}
        self.save("config/config.json", self.config)
        self.save("data/api_keys.json", {"version": 1, "keys": []})

    def save(self, relative, value):
        path = self.source / relative
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(json.dumps(value), encoding="utf-8")

    def test_existing_engine_preserves_every_field_except_schedule_enabled_and_hold(self):
        state = engine_fixture()
        self.save("data/task-engine.json", state)
        before = (self.source / "data/task-engine.json").read_bytes()
        report = m.migrate(self.source, self.dest, apply=True, offline=True)
        after = json.loads((self.dest / "data/task-engine.json").read_text(encoding="utf-8"))
        expected = copy.deepcopy(state)
        for row in expected["schedules"].values():
            row["enabled"] = False
        expected["offline_migration_hold"] = True
        self.assertEqual(after, expected)
        self.assertEqual((self.source / "data/task-engine.json").read_bytes(), before)
        self.assertEqual(report["task_engine"]["mode"], "preserved")
        self.assertTrue(report["task_engine"]["automatic_resume_disabled"])
        self.assertEqual(json.loads((self.dest / "config/config.json").read_text())["unknown_config"],
                         self.config["unknown_config"])

    def test_engine_size_checks_copy_and_first_boot_before_staging(self):
        # Use a small budget to exercise the actual dry-run and copy paths.
        # The source fits; the copy adds the hold, then Go adds the ID maps.
        state = engine_fixture()
        state['future_field'] = '合成数据'
        path = self.source / 'data/task-engine.json'
        def encode(doc):
            return json.dumps(doc, ensure_ascii=False, separators=(',', ':')).encode('utf-8')

        original = encode(state)
        path.write_bytes(original)
        state['offline_migration_hold'] = True
        for plan in state['schedules'].values():
            plan['enabled'] = False
        copy_size = len(encode(state))
        state['offline_migration_pause'] = {'runs': {'held-run': True},
                                            'schedules': dict.fromkeys(state['schedules'], True)}
        boot_size = len(encode(state))
        for budget in (copy_size - 1, boot_size - 1):
            self.assertLess(len(original), budget)
            for apply in (False, True):
                target = self.root / f'limit-{budget}-{apply}'
                with self.subTest(budget=budget, apply=apply), mock.patch.object(m, 'MAX_ENGINE_BYTES', budget, create=True):
                    with self.assertRaisesRegex(m.MigrationError, 'task_engine_output_too_large'):
                        m.migrate(self.source, target, apply=apply, offline=True)
                    self.assertFalse(target.exists())
                    self.assertFalse(target.with_name(target.name + '.migration-staging').exists())
                    self.assertEqual(path.read_bytes(), original)
        with mock.patch.object(m, 'MAX_ENGINE_BYTES', boot_size, create=True):
            m.migrate(self.source, self.dest, apply=True, offline=True)
            copied = (self.dest / 'data/task-engine.json').read_bytes()
            self.assertLessEqual(len(copied), boot_size)
            self.assertEqual(json.loads(copied)['future_field'], state['future_field'])

    def test_engine_size_includes_go_json_escaping(self):
        state = engine_fixture()
        state['future_field'] = '<>&\u2028\u2029' * 512
        source = self.source / 'data/task-engine.json'
        source.write_bytes(json.dumps(state, ensure_ascii=False).encode('utf-8'))
        with mock.patch.object(m, 'MAX_ENGINE_BYTES', source.stat().st_size + 2048, create=True):
            with self.assertRaisesRegex(m.MigrationError, 'task_engine_output_too_large'):
                m.migrate(self.source, self.dest, apply=True, offline=True)
        self.assertFalse(self.dest.exists())
        self.assertFalse(self.dest.with_name(self.dest.name + '.migration-staging').exists())

    def test_engine_follows_configured_state_directory(self):
        self.config["state_file"] = "./data/custom/state.json"
        self.save("config/config.json", self.config)
        state = engine_fixture()
        self.save("data/custom/task-engine.json", state)
        m.migrate(self.source, self.dest, apply=True, offline=True)
        after = json.loads((self.dest / "data/custom/task-engine.json").read_text())
        self.assertEqual(after["work"], state["work"])
        self.assertEqual(after["attempts"], state["attempts"])
        self.assertTrue(after["offline_migration_hold"])
        self.assertFalse((self.dest / "data/task-engine.json").exists())

    def test_existing_engine_ignores_obsolete_legacy_schedule_config(self):
        self.config["schedule"] = {"checkin_hours": ["obsolete"]}
        self.save("config/config.json", self.config)
        self.save("data/task-engine.json", engine_fixture())
        report = m.migrate(self.source, self.dest)
        self.assertEqual(report["task_engine"]["mode"], "preserved")
        self.assertFalse(self.dest.exists())

    def test_unsupported_or_malformed_engine_stops_before_staging(self):
        cases = [{"version": 99}, {"version": 3}, {"version": True},
                 {**engine_fixture(), "schedules": []},
                 {**engine_fixture(), "work": []},
                 {**engine_fixture(), "runs": {}},
                 {**engine_fixture(), "schedules": {"bad": {"enabled": "false"}}}]
        for index, state in enumerate(cases):
            with self.subTest(case=state.get("version")):
                self.save("data/task-engine.json", state)
                target = self.dest.with_name("invalid-" + str(index))
                with self.assertRaisesRegex(m.MigrationError, "task_engine"):
                    m.migrate(self.source, target, apply=True, offline=True)
                self.assertFalse(target.exists())
                self.assertFalse(target.with_name(target.name + ".migration-staging").exists())

    def test_copy_of_previous_migration_resets_only_its_control_snapshot(self):
        state = engine_fixture()
        state["offline_migration_hold"] = True
        state["offline_migration_pause"] = {"runs": {}, "schedules": {}}
        self.save("data/task-engine.json", state)
        m.migrate(self.source, self.dest, apply=True, offline=True)
        after = json.loads((self.dest / "data/task-engine.json").read_text())
        self.assertTrue(after["offline_migration_hold"])
        self.assertNotIn("offline_migration_pause", after)
        self.assertEqual(after["work"], state["work"])
        self.assertEqual(after["uncertain"], state["uncertain"])

    def test_new_legacy_engine_also_has_persistent_automatic_resume_hold(self):
        m.migrate(self.source, self.dest, apply=True, offline=True)
        after = json.loads((self.dest / "data/task-engine.json").read_text())
        self.assertTrue(after.get("offline_migration_hold"))
        self.assertTrue(all(row["enabled"] is False for row in after["schedules"].values()))

    def registry_paths(self):
        return ("./data/api_keys.json", str(self.source / "data/api_keys.json"),
                str(self.root / "absent/app/data/api_keys.json"))

    def test_remapped_registry_missing_master_is_rejected_like_relative_path(self):
        self.save("data/api_keys.json", {"version": 1, "keys": [{"id": "fixture", "name": "fixture",
                  "sha256": hashlib.sha256(b"synthetic-only").hexdigest(), "encrypted_key": "synthetic-only"}]})
        for path in self.registry_paths():
            with self.subTest(form=path):
                self.config["api_keys_file"] = path
                self.save("config/config.json", self.config)
                with self.assertRaisesRegex(m.MigrationError, "original_master_key"):
                    m.migrate(self.source, self.dest, apply=True, offline=True)
                self.assertFalse(self.dest.exists())

    def test_remapped_registry_bad_schema_is_rejected_like_relative_path(self):
        self.save("data/api_keys.json", {"version": 999, "keys": []})
        for path in self.registry_paths():
            with self.subTest(form=path):
                self.config["api_keys_file"] = path
                self.save("config/config.json", self.config)
                with self.assertRaisesRegex(m.MigrationError, "invalid_key_registry_schema"):
                    m.migrate(self.source, self.dest)

    def test_remapped_valid_registry_keeps_count_identity_and_original_master(self):
        self.save("data/api_keys.json", {"version": 1, "keys": [{"id": "fixture", "name": "fixture",
                  "sha256": hashlib.sha256(b"synthetic-only").hexdigest(), "encrypted_key": "synthetic-only"}]})
        (self.source / "data/api_keys.json.enc-key").write_bytes(bytes(range(32)))
        for index, path in enumerate(self.registry_paths()):
            with self.subTest(form=path):
                self.config["api_keys_file"] = path
                self.save("config/config.json", self.config)
                target = self.dest.with_name("copy-" + str(index))
                report = m.migrate(self.source, target, apply=True, offline=True)
                self.assertEqual(report["encrypted_key_records"], 1)
                for name in ("api_keys.json", "api_keys.json.enc-key"):
                    self.assertEqual((target / "data" / name).read_bytes(), (self.source / "data" / name).read_bytes())

    def test_remapped_registry_uses_export_even_when_original_location_exists(self):
        original = self.root / "other/app/data/api_keys.json"
        original.parent.mkdir(parents=True)
        original.write_text(json.dumps({"version": 999, "keys": []}), encoding="utf-8")
        self.config["api_keys_file"] = str(original)
        self.save("config/config.json", self.config)
        m.migrate(self.source, self.dest, apply=True, offline=True)
        self.assertEqual(json.loads((self.dest / "data/api_keys.json").read_text()), {"version": 1, "keys": []})
        self.assertEqual(json.loads(original.read_text())["version"], 999)

    def test_registry_inside_excluded_diagnostics_stops_before_staging(self):
        self.config["api_keys_file"] = "./data/logs/api_keys.json"
        self.save("config/config.json", self.config)
        self.save("data/logs/api_keys.json", {"version": 1, "keys": []})
        with self.assertRaisesRegex(m.MigrationError, "key_registry_not_in_copy_set"):
            m.migrate(self.source, self.dest, apply=True, offline=True)
        self.assertFalse(self.dest.exists())
        self.assertFalse(self.dest.with_name(self.dest.name + ".migration-staging").exists())

    def test_engine_inside_excluded_diagnostics_stops_before_staging(self):
        self.config["state_file"] = "./data/logs/state.json"
        self.save("config/config.json", self.config)
        self.save("data/logs/task-engine.json", engine_fixture())
        with self.assertRaisesRegex(m.MigrationError, "task_engine_not_in_copy_set"):
            m.migrate(self.source, self.dest, apply=True, offline=True)
        self.assertFalse(self.dest.exists())
        self.assertFalse(self.dest.with_name(self.dest.name + ".migration-staging").exists())


if __name__ == "__main__":
    unittest.main()
