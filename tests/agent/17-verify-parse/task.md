In this module, `ovid test` passes today, but `ovid verify` refutes `ParseNonNeg` because of a missing overflow guard (and missing loop invariants).

Fix `ParseNonNeg` in `vparse/main.ov` so that:
1. It parses non-empty decimal strings into non-negative `i64`, rejecting empty strings, non-digit characters, and values larger than `9223372036854775807` by returning `0, 1` without overflowing or trapping.
2. Its `// @ensures err != 0 || result >= 0` contract remains intact.
3. Both `ovid test` and `ovid verify` pass cleanly (you can inspect failures with `ovid verify` and guard edits with `ovid replace <id> --verify`).
