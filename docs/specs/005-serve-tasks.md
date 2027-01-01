# 005 Serving grade 5 and 6 (tasks)

Goal: a grade 5 or 6 child is served in their own year window, never far below. Effective grade = min(child grade, worlds.grade_max); floor = effective - 1 (child grade 5 and 6 only, grade-true play on). Grades 1 to 4 are unchanged.

- [x] T1 engine: Graph.SetWorldGradeMax, EffectiveGrade, GradeFloor, WorldGradeMax; bankIn/PlayableFor/WindowFor count only [floor, effective] for grade 5 and 6 (old-rules fallback never below grade_max-1). MinBankQuestions stays 8.
- [x] T2 app: syncBank feeds worlds.grade_max to the graph.
- [x] T3 scene_only.go: clamp to the world's grade_max (approved rows only as fallback when unknown), floor on every tier, RankGradeFloor.
- [x] T4 game_session.go pickQuestion: scene-only world with no approved question for the child returns 409 no_question_available, never falls through to curated/generated plain questions. Other worlds unchanged.
- [x] T5 bankOnlyWorlds adds histoires, english, francais (only list; cmd/seed and appconfig lists mean something else).
- [x] T6 contentdb: RankGradeFloor; pickCurated, reserveBankGradeTrue and the re-serve query use the floor.
- [x] T7 tests: engine/serve_grade56_test.go, contentdb/pick_test.go, app/serve_grade56_test.go (24 chapters x 5 beats, g5 and g6, plain and scene-only, grade_max 6 and 4, hole closed).
- [x] T8 removed TestSceneOnlyListedWorldWithoutApprovedPlaysAsBefore (contradicted T4).
