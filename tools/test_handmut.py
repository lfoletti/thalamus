#!/usr/bin/env python3 -I
"""Tests du cœur pur de handmut.py : python3 -I tools/test_handmut.py"""
import contextlib
import importlib.util
import io
import subprocess
import sys
import tempfile
import unittest
from unittest import mock
from pathlib import Path

spec = importlib.util.spec_from_file_location("handmut", Path(__file__).resolve().parent / "handmut.py")
hm = importlib.util.module_from_spec(spec)
spec.loader.exec_module(hm)


class UnsplitArguments(unittest.TestCase):
    # zsh ne coupe pas une variable sans guillemets : T='-count=1 -run X ./p/'
    # passé en $T arrive à go test comme un seul argument (16.12.2026).
    def test_a_flag_that_carries_a_space_is_refused(self):
        self.assertEqual(hm.unsplit(["-count=1 -run X ./relay/"]), "-count=1 -run X ./relay/")

    def test_separate_arguments_pass(self):
        self.assertIsNone(hm.unsplit(["-count=1", "-run", "TestA|TestB", "./relay/"]))

    def test_a_run_pattern_with_a_space_passes(self):
        self.assertIsNone(hm.unsplit(["-run", "TestA TestB", "./relay/"]))


class Verdict(unittest.TestCase):
    def test_a_failing_test_kills(self):
        self.assertEqual(hm.verdict(1, "--- FAIL: TestX (0.00s)\nFAIL\nFAIL\tpkg\t0.1s\n"), "killed")

    def test_a_mutant_that_does_not_build_is_an_error(self):
        # Le 16.12.2026, trois mutants « tués » ne compilaient pas (variable
        # inutilisée) : ils ne prouvaient rien.
        self.assertEqual(hm.verdict(1, "# pkg\n./a.go:3: declared and not used: x\nFAIL\tpkg [build failed]\n"), "error")
        self.assertEqual(hm.verdict(1, "FAIL\tpkg [setup failed]\n"), "error")

    def test_passing_tests_survive(self):
        self.assertEqual(hm.verdict(0, "ok  \tpkg\t0.3s\n"), "survived")

    def test_go_test_refusing_its_arguments_is_an_error(self):
        out = 'invalid value "1 -run X ./relay/" for flag -count: parse error\nusage: go test [build/test flags]\n'
        self.assertEqual(hm.verdict(2, out), "error")

    def test_no_test_run_is_an_error(self):
        self.assertEqual(hm.verdict(0, "ok  \tpkg\t0.3s [no tests to run]\n"), "error")

    def test_one_package_without_matching_test_among_others_survives(self):
        self.assertEqual(hm.verdict(0, "ok  \ta\t0.3s\nok  \tb\t0.1s [no tests to run]\n"), "survived")

    def test_an_exit_code_without_a_fail_line_is_an_error(self):
        # un paquet passe, un autre est refusé sans ligne FAIL (chemin invalide).
        self.assertEqual(hm.verdict(1, 'ok  \ta\t0.3s\nmalformed import path "b c": invalid char\n'), "error")


class Main(unittest.TestCase):
    """main() end to end, git and go test replaced by fakes."""

    def run_main(self, gotest, go_code, go_out):
        with tempfile.TemporaryDirectory() as repo:
            path = Path(repo) / "a.go"
            path.write_text("package a\nconst x = 1\n")

            def fake(cmd, **kw):
                if cmd[0] == "git":
                    return subprocess.CompletedProcess(cmd, 0, "", "")
                self.assertIn("const x = 2", path.read_text())
                return subprocess.CompletedProcess(cmd, go_code, go_out, "")

            argv = ["handmut", "--repo", repo, "--file", "a.go", "--old", "x = 1", "--new", "x = 2", "--", *gotest]
            out, err = io.StringIO(), io.StringIO()
            with mock.patch.object(hm.subprocess, "run", side_effect=fake), mock.patch.object(sys, "argv", argv), \
                    contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
                code = hm.main()
            self.assertEqual(path.read_text(), "package a\nconst x = 1\n")
            return code, out.getvalue() + err.getvalue()

    def test_an_unsplit_argument_is_refused_before_any_mutation(self):
        with mock.patch.object(hm.subprocess, "run") as run, mock.patch.object(sys, "argv", ["handmut", "--repo", "/nowhere", "--file", "a.go", "--old", "a", "--new", "b", "--", "-count=1 -run X ./p/"]), \
                contextlib.redirect_stderr(io.StringIO()) as err:
            self.assertEqual(hm.main(), 2)
        run.assert_not_called()
        self.assertIn("non coupé", err.getvalue())

    def test_a_refused_run_exits_2(self):
        code, text = self.run_main(["-count=1"], 2, 'invalid value "x" for flag -count\n')
        self.assertEqual(code, 2)
        self.assertIn("ni tué ni survivant", text)

    def test_a_killed_mutant_exits_0(self):
        self.assertEqual(self.run_main(["-count=1"], 1, "--- FAIL: TestX (0.00s)\nFAIL\tp\t0.1s\n")[0], 0)

    def test_a_survivor_exits_1(self):
        self.assertEqual(self.run_main(["-count=1"], 0, "ok  \tp\t0.1s\n")[0], 1)


if __name__ == "__main__":
    unittest.main()
