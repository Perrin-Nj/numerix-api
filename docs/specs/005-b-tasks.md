# 005 B0 + B1 tasks (API): validator ramp rules and grade cap 6

- [x] T1 B0: `content.GradeRamp` (internal/content/ramp.go): ramp_grade (min and mean difficulty, grade mean rising) and ramp_quest (mean, quest k+1 > k) per world/skill, only where the higher grade is 5 or 6; wired in seedload validate; negative fixtures in ramp_test.go.
- [x] T2 B1: caps 4 -> 6 in platform_children.go (create, update), validate.go GradeQuota, adminapi/content.go coverage; OpenAPI child grade and catalog grade param max 6 (scene row/col untouched); api.gen.go regenerated (oapi-codegen v2.8.0).
- [x] T3 tests: matrix_test grade <= 6, seedload apply_test grade window 1..6, platform_test creates grade 5/6 and refuses 7.
- [x] T4 fail closed: pickSceneOnly ranks a grade > 4 child as the top year the world has (4 today); test TestSceneOnlyAboveGrade4ServesTopYear.
- [x] T5 home: recent_cards capped at 4 (homeRecentCards); TestHomeRecentCardsCapped.
- [x] T6 zero change: seed grade_max stays <= 4; seed dry-run on a seeded db shows 0 changes; Q1 warning list identical before and after.

Not done here: 1..4 simulation loops (simulation/gradetrue/feed_discover/scene_only/style tests) keep 1..4 because the seed has no grade 5/6 data; extend when launch-world content lands.
