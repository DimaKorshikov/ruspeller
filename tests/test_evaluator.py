"""Unit tests for the versioned spelling benchmark evaluator (benchmarks/compare_models.py)."""
from __future__ import annotations

import sys
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "benchmarks"))

import compare_models as cm  # noqa: E402


class TestBenchmarkEvaluatorV2(unittest.TestCase):
    def test_length_mismatch_raises(self) -> None:
        with self.assertRaises(ValueError):
            cm.score_predictions(["кот", "пес"], ["кот"], ["кот", "пес"])

    def test_pure_insertions_separated_from_broken_clean(self) -> None:
        # Source & gold = "кот", pred = "кот спит дома" -> original clean word "кот" preserved,
        # 2 extra inserted words reported separately (broken_rate_pct must stay <= 100%, in fact 0%!)
        res = cm.score_predictions(["кот"], ["кот"], ["кот спит дома"])
        self.assertEqual(res["clean_words"], 1)
        self.assertEqual(res["broken_clean"], 0)
        self.assertEqual(res["broken_rate_pct"], 0.0)
        self.assertEqual(res["extra_insertions"], 2)
        self.assertEqual(res["precision"], 0.0)

    def test_adjacent_one_to_one_edits_scored_independently(self) -> None:
        # Two adjacent 1-to-1 typos where model fixes ONLY the first one correctly
        res = cm.score_predictions(
            ["првиет телеыон"],
            ["привет телефон"],
            ["привет телеыон"],
        )
        self.assertEqual(res["gold_edits"], 2)
        self.assertEqual(res["tp"], 1)
        self.assertEqual(res["fn"], 1)
        self.assertEqual(res["wrong_fix_on_typo"], 0)
        self.assertEqual(res["broken_clean"], 0)
        self.assertEqual(res["precision"], 100.0)
        self.assertEqual(res["recall"], 50.0)

    def test_split_and_merge_spans(self) -> None:
        # 1->2 split repaired exactly + 2->1 merge repaired exactly
        res = cm.score_predictions(
            ["купитьтелефон и в месте"],
            ["купить телефон и вместе"],
            ["купить телефон и вместе"],
        )
        self.assertEqual(res["gold_edits"], 2)
        self.assertEqual(res["tp"], 2)
        self.assertEqual(res["broken_clean"], 0)
        self.assertEqual(res["precision"], 100.0)
        self.assertEqual(res["recall"], 100.0)
        self.assertEqual(res["f1"], 100.0)

    def test_clean_word_deleted_or_replaced_counts_as_broken(self) -> None:
        res = cm.score_predictions(
            ["купить макита руб"],
            ["купить макита руб"],
            ["купить макета рыб"],
        )
        self.assertEqual(res["clean_words"], 3)
        self.assertEqual(res["broken_clean"], 2)
        self.assertAlmostEqual(res["broken_rate_pct"], 66.667, places=2)

    def test_repeated_words_and_gold_invariant(self) -> None:
        # Repeated clean tokens alongside a single typo must align cleanly and satisfy tp+wrong+fn == gold_edits
        res = cm.score_predictions(
            ["кот кот телеыон кот"],
            ["кот кот телефон кот"],
            ["кот кот телефон кот"],
        )
        self.assertEqual(res["gold_edits"], 1)
        self.assertEqual(res["tp"], 1)
        self.assertEqual(res["wrong_fix_on_typo"], 0)
        self.assertEqual(res["fn"], 0)
        self.assertEqual(res["broken_clean"], 0)
        self.assertEqual(res["clean_words"], 3)
        self.assertEqual(res["tp"] + res["wrong_fix_on_typo"] + res["fn"], res["gold_edits"])


if __name__ == "__main__":
    unittest.main()
