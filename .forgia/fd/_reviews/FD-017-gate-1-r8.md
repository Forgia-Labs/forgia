# FD-017 revision 8 compatibility delta review

31 December 2026. Recorded by the Zimacorp release coordinator from the
independent Codex review of the frozen `FD-017-amend-r8` packet. All 15
manifest entries and both Markdown bindings were verified.

| Object | Contract SHA-256 | Markdown SHA-256 | Verdict |
| --- | --- | --- | --- |
| FD-017 revision 8 | `bb78fd938c0266d8537e914e2ba2a0d3e7fe96ef24d17e3aba252b60182ae152` | `b995c375311f34fb0402d52703e293a73be65d2d1263888478accab5f8cffdcb` | Pass |
| SDD-001 revised contract | `fc73b58f3e82fa7f536a3a162de7b95c65064c817db5cba6496aa5815edde043` | `aade19f65705f4c09a54f914488b8de1cfb92807813dba2b1a91db527ea98a3b` | Pass |

The legacy SDD template stays byte-identical. Only the ten listed planning
lines may be replaced one for one in the existing compatibility check, with
the golden files unchanged. `vault.Open` and its paired wrapper do not write
or lock. The dependent SDD designs require no change. Source review and
execution evidence remain required under the revised attempt.
