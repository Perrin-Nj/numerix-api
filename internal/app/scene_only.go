package app

// Scene-only worlds (platform.scenes_only_worlds): while platform.scenes_enabled is on, such a world serves only
// questions that are in the approved scene list AND carry a scene document. When the skill has none left for this
// child, the nearest approved question of the same world is served instead, never a plain one.

import (
	"context"
	"database/sql"
	"slices"

	"github.com/Perrin-Nj/numerix-api/internal/appconfig"
	"github.com/Perrin-Nj/numerix-api/internal/contentdb"
)

// sceneRow is an approved bank question of the world with what the picker needs to rank it.
type sceneRow struct {
	contentdb.Candidate
	skill     string
	servedAt  string // "" = this child never saw it
	inSession bool
}

// sceneOnlyWorld reports whether the world serves only scene questions under this config.
func sceneOnlyWorld(cfg appconfig.Platform, world string) bool {
	return cfg.ScenesEnabled && slices.Contains(cfg.ScenesOnlyWorlds, world)
}

// sceneRows lists the published, approved questions of the world that have a scene document.
func (s *Server) sceneRows(ctx context.Context, tx *sql.Tx, sessionID, childID, world string) ([]sceneRow, error) {
	rows, err := tx.QueryContext(ctx, `SELECT b.id, b.version, b.type, b.grade, b.difficulty, COALESCE(json_extract(b.content_json, '$.style'), ''), b.skill_id,
		COALESCE((SELECT MAX(cq.served_at) FROM questions sq JOIN child_questions cq ON cq.question_id = sq.id WHERE sq.bank_id = b.id AND cq.child_id = ?), ''),
		EXISTS(SELECT 1 FROM questions sq JOIN beats be ON be.question_id = sq.id WHERE sq.bank_id = b.id AND be.session_id = ?)
		FROM bank_questions b WHERE b.world_id = ? AND b.status = 'published' AND COALESCE(b.scene, '') <> '' ORDER BY b.id`, childID, sessionID, world)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []sceneRow
	for rows.Next() {
		var r sceneRow
		if err := rows.Scan(&r.ID, &r.Version, &r.Type, &r.Grade, &r.Difficulty, &r.Style, &r.skill, &r.servedAt, &r.inSession); err != nil {
			return nil, err
		}
		if approvedScenes[r.ID] {
			out = append(out, r)
		}
	}
	return out, rows.Err()
}

// pickSceneOnly chooses a scene question for a scene-only world. ok is false when the world has no approved scene
// question at all or none in the child's year window (the caller then refuses the chapter, never serves a plain question). reserved is true when the child had seen it already.
// Order of preference: never seen before re-served; inside each, this skill in the grade window, this skill at or
// below the grade, any skill of the world in the window, at or below the grade, then any year.
func (s *Server) pickSceneOnly(ctx context.Context, tx *sql.Tx, sessionID, childID, world, skill string, grade int, avoidShape string) (id, shape string, reserved, ok bool, err error) {
	all, err := s.sceneRows(ctx, tx, sessionID, childID, world)
	if err != nil || len(all) == 0 {
		return "", "", false, false, err
	}
	// Fail closed above grade 4: scene content tops out at the highest year the world has, so a g5/g6 child is
	// ranked as a child of that year (never widened to a lower tier). Grades 1 to 4 are untouched.
	floor := s.game().graph.GradeFloor(world, grade) // grade 5 and 6: no question below the year before the effective grade
	if grade > 4 {
		if wm := s.game().graph.WorldGradeMax(world); wm > 0 {
			grade = min(grade, wm) // the world's own top year (worlds.grade_max), not the top of what is approved
		} else {
			top := 4
			for _, r := range all {
				top = max(top, r.Grade)
			}
			grade = min(grade, top)
		}
	}
	lo := 0
	cfg := s.plConfig(ctx)
	if cfg.GradeWindow && s.game().graph.WindowFor(world, grade) {
		lo = grade - 1
	}
	lo = max(lo, floor)
	tiers := []func(r sceneRow) bool{
		func(r sceneRow) bool { return r.skill == skill && r.Grade >= lo && r.Grade <= grade },
		func(r sceneRow) bool { return r.skill == skill && r.Grade >= floor && r.Grade <= grade },
		func(r sceneRow) bool { return r.Grade >= lo && r.Grade <= grade },
		func(r sceneRow) bool { return r.Grade >= floor && r.Grade <= grade },
		func(r sceneRow) bool { return r.Grade >= floor },
	}
	pick := func(keep func(sceneRow) bool) []sceneRow {
		var out []sceneRow
		for _, r := range all {
			if keep(r) {
				out = append(out, r)
			}
		}
		return out
	}
	var served int
	if err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM child_questions WHERE child_id = ?`, childID).Scan(&served); err != nil {
		return "", "", false, false, err
	}
	mastery := s.game().graph.GradePrior(skill, grade, cfg.GradePriorBase, cfg.GradePriorStep)
	for _, in := range tiers { // a question this child never saw
		pool := pick(func(r sceneRow) bool { return r.servedAt == "" && in(r) })
		if len(pool) == 0 {
			continue
		}
		cands := make([]contentdb.Candidate, len(pool))
		for i, r := range pool {
			cands[i] = r.Candidate
		}
		best, found := contentdb.RankGradeFloor(cands, childID, avoidShape, contentdb.TargetDifficulty(mastery), grade, served, floor)
		if !found {
			continue
		}
		i := slices.IndexFunc(pool, func(r sceneRow) bool { return r.ID == best.ID })
		id, shape, err = s.serveBank(ctx, tx, pool[i].ID, pool[i].Version, pool[i].skill)
		return id, shape, false, err == nil, err
	}
	for _, fresh := range []bool{true, false} { // all seen: the one seen longest ago, preferably not in this chapter
		for _, in := range tiers {
			pool := pick(func(r sceneRow) bool { return r.servedAt != "" && in(r) && (!fresh || !r.inSession) })
			if len(pool) == 0 {
				continue
			}
			best := slices.MinFunc(pool, func(a, b sceneRow) int {
				if x, y := a.Type == avoidShape, b.Type == avoidShape; x != y {
					if x {
						return 1
					}
					return -1
				}
				if a.servedAt != b.servedAt {
					if a.servedAt < b.servedAt {
						return -1
					}
					return 1
				}
				return 0
			})
			err = tx.QueryRowContext(ctx, `SELECT q.id, q.shape FROM questions q JOIN child_questions cq ON cq.question_id = q.id
				WHERE q.bank_id = ? AND cq.child_id = ? ORDER BY cq.served_at DESC LIMIT 1`, best.ID, childID).Scan(&id, &shape)
			if err != nil {
				return "", "", false, false, err
			}
			now := plTS(s.game().now())
			if _, err = tx.ExecContext(ctx, `UPDATE child_questions SET served_at = ? WHERE child_id = ? AND question_id = ?`, now, childID, id); err != nil {
				return "", "", false, false, err
			}
			_, err = tx.ExecContext(ctx, `UPDATE questions SET served_count = served_count + 1 WHERE id = ?`, id)
			return id, shape, true, err == nil, err
		}
	}
	return "", "", false, false, nil
}
