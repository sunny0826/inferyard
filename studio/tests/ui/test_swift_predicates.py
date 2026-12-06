"""Guard against XCUITest NSPredicate string operators on heterogeneously typed AXValue."""

from __future__ import annotations

import re
import unittest
from pathlib import Path

UI_TESTS_DIR = Path(__file__).resolve().parent
UNSAFE_VALUE_PREDICATE_RE = re.compile(
    r"\bvalue\s+(?:CONTAINS|BEGINSWITH|ENDSWITH|MATCHES|LIKE)\b",
    re.IGNORECASE,
)


class TestSwiftPredicates(unittest.TestCase):
    def test_no_string_predicate_operators_on_value(self) -> None:
        offenders: list[str] = []
        for swift_file in sorted(UI_TESTS_DIR.glob("*.swift")):
            for lineno, line in enumerate(swift_file.read_text(encoding="utf-8").splitlines(), start=1):
                if UNSAFE_VALUE_PREDICATE_RE.search(line):
                    offenders.append(f"{swift_file.name}:{lineno}: {line.strip()}")
        self.assertEqual(
            offenders,
            [],
            "String operators on AXValue throw NSInvalidArgumentException when encountering "
            "NSNumber values (headings, checkboxes, disclosures, progress indicators); "
            "match label/title instead:\n" + "\n".join(offenders),
        )


if __name__ == "__main__":
    unittest.main()
