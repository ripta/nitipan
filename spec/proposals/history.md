# History

| Milestones | Depends on | Note |
|------------|------------|------|
| NIT-001 M1-M4 | None | |
| NIT-002 M1-M3 | NIT-001 | Resource leases extend NIT-001's claim, liveness, and break rules |
| NIT-003 M1-M3 | NIT-001 | Sub-leases extend NIT-001's overlap rule and need its amendments |
| NIT-005 M1 | None | Local fencing needs no broker, so it lands first. Split from M2-M3: the broker comes between |
| NIT-004 M1-M2 | None | Split at M2: NIT-005 M2 takes tokens from the grants M2 adds |
| NIT-005 M2 | NIT-004 M2 | Tokens ride on NIT-004 M2's broker grants. Split from M1 and M3 |
| NIT-004 M3 | NIT-004 M2 | Split from M1-M2: NIT-005 M2 lands on the new grant path first |
| NIT-007 M1 | NIT-004 M3 | Mail addresses go through NIT-004 M3's discovery queries. Split from M2: NIT-005 M3 goes between |
| NIT-005 M3 | NIT-005 M2 | Split from M2: Claude Code mail lands first |
| NIT-007 M2 | NIT-007 M1 | Split from M1: NIT-005 M3 goes between |
| NIT-006 M1-M3 | NIT-007 M1, NIT-004 M3 | Binds the labels NIT-007 M1 pins. M2 filters NIT-004 M3's discovery |
| NIT-008 M1-M4 | NIT-005 M1, NIT-007 M2, NIT-004 M3 | M2 extends NIT-005 M1's hook, M3 rings NIT-007's wake paths, M4 reads NIT-004 M3's discovery |
| NIT-009 M1-M3 | None | |
| NIT-010 M1-M3 | None | Fixes spec/bugs/20261114-cli-tests-near-go-timeout.md. M3 runs only if M2 misses 300 s |
| NIT-011 M1-M5 | None | |
