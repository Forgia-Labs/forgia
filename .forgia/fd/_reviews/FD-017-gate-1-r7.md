# FD-017 revision 7 delta review

31 December 2026. Recorded by the Zimacorp release coordinator from the
independent Codex review of the frozen `FD-017-amend-r7` packet on Workbench.
The reviewer did not author either document and verified all 27 entries in
the packet manifest.

| Object | Contract SHA-256 | Markdown SHA-256 | Verdict |
| --- | --- | --- | --- |
| FD-017 revision 7 | `2fe298eb6e2a03c7502b2abc4907f0ba8e502601f5a7d201b806b51458eae6d4` | `73cb55f219f96f42a9d519d43f7a2591af59214d1de0678e496d56f087730a45` | Pass |
| SDD-001 revised contract | `8824ff10190da0cae67c51feae38f32dd4afd8e0a9875aab9d1cca35537e73fb` | `5c8acbc7e2bcfd627008f31228e288e6f6abb524ce3a9aed62abaa9a2b86d7f7` | Pass |

The amendment preserves existing integrity verification for indexed guides
and limits content reads and exposure to named guides. The SDD has exact
write paths and owns the shared ignore evaluator. The compatibility check
normalizes only the new `--guide` help line and preserves golden bytes.

Run the constructor and ignore-evaluator cases explicitly if their tests sit
outside the packages in the SDD test command. The source change and its tests
remain subject to independent review. This receipt binds only the design
revisions in the table.
