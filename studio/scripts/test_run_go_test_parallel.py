from __future__ import annotations

import pathlib
import sys
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import run_go_test_parallel as runner


class RunGoTestParallelTests(unittest.TestCase):
    def test_parse_shard_valid_and_invalid(self) -> None:
        self.assertEqual(runner.parse_shard("1/3"), runner.ShardSpec(index=1, total=3))
        self.assertEqual(runner.parse_shard("3/3"), runner.ShardSpec(index=3, total=3))
        for bad in ("0/2", "3/2", "1/0", "1", "a/b"):
            with self.assertRaises(ValueError):
                runner.parse_shard(bad)

    def test_parse_listed_tests_filters_and_sorts(self) -> None:
        raw = "\n".join(
            [
                "TestZeta",
                "BenchmarkSomething",
                "TestAlpha",
                "ok  inferyard/studio/internal/pages 0.1s",
                "TestAlpha",
                "Example",
                "ExampleFoo",
                "FuzzSeed",
            ]
        )
        self.assertEqual(
            runner.parse_listed_tests(raw),
            ["Example", "ExampleFoo", "FuzzSeed", "TestAlpha", "TestZeta"],
        )

    def test_shards_are_disjoint_and_exhaustive(self) -> None:
        tests = [f"TestCase{i:03d}" for i in range(233)]
        for total in (2, 3):
            shards = [
                runner.select_shard(tests, runner.ShardSpec(index=i, total=total))
                for i in range(1, total + 1)
            ]
            combined = [name for shard in shards for name in shard]
            self.assertEqual(len(combined), len(set(combined)))
            self.assertEqual(sorted(combined), tests)

    def test_build_batches_pattern_and_other_packages(self) -> None:
        batches = runner.build_batches(["TestA", "TestB", "TestC", "TestD", "TestE"], 2)
        self.assertEqual(batches, [("TestA", "TestB"), ("TestC", "TestD"), ("TestE",)])
        self.assertEqual(runner.build_run_pattern(batches[0]), "^(TestA|TestB)$")
        with self.assertRaises(ValueError):
            runner.build_batches(["TestA"], 0)
        others = runner.filter_other_packages(
            [
                "inferyard/studio",
                "inferyard/studio/internal/core",
                "inferyard/studio/internal/pages",
                "inferyard/studio/internal/core",
                "",
            ],
            "inferyard/studio/internal/pages",
        )
        self.assertEqual(others, ["inferyard/studio", "inferyard/studio/internal/core"])


if __name__ == "__main__":
    unittest.main()
