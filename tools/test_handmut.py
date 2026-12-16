#!/usr/bin/env python3 -I
"""Tests du cœur pur de handmut.py : python3 -I tools/test_handmut.py"""
import importlib.util
import unittest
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


if __name__ == "__main__":
    unittest.main()
