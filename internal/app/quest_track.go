package app

// Quest track (spec 004): quests of a grade unlock one after the other, and a quest session serves only the questions
// of that quest, of its grade and inside its difficulty band. Everything here is behind platform.quest_track.worlds
// (empty by default): a world that is not listed never reaches this file, so it plays exactly as before.

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"time"

	"github.com/Perrin-Nj/numerix-api/api"
	"github.com/Perrin-Nj/numerix-api/internal/appconfig"
	"github.com/Perrin-Nj/numerix-api/internal/contentdb"
	"github.com/Perrin-Nj/numerix-api/internal/engine"
	"github.com/Perrin-Nj/numerix-api/internal/httpapi"
)

// trackState is the state of one quest for one child.
type trackState struct {
	quest   contentdb.QuestRow
	state   api.NodeState
	locked  bool // locked_reason = previous_quest
	byLevel bool // opened as done by placement
	stars   int  // best first-try correct count of a completed chapter, 0 to 5
}

func (t trackState) done() bool { return t.state == api.NodeStateMastered }

// trackOn reports whether the world is on the quest track, with the setting.
func (s *Server) trackOn(ctx context.Context, world string) (appconfig.QuestTrack, bool) {
	qt := s.plConfig(ctx).QuestTrack
	return qt, slices.Contains(qt.Worlds, world)
}

// questMastery is the child's mastery of a quest skill: the BKT value once the skill was practised, else the grade
// prior. seen tells which one it is (placement only trusts a practised skill).
func (s *Server) questMastery(cfg appconfig.Platform, prof *engine.Profile, q contentdb.QuestRow, now time.Time) (m float64, seen bool) {
	if _, ok := prof.States[q.Skill]; ok {
		return prof.Mastery(q.Skill, now), true
	}
	return s.game().graph.GradePrior(q.Skill, q.Grade, cfg.GradePriorBase, cfg.GradePriorStep), false
}

// questStars reads, from the sessions of the child in the world, the best first-try correct count of a completed
// chapter per quest and which quests were started (FR-014: no second progress table).
func (s *Server) questStars(ctx context.Context, childID, world string) (stars map[string]int, started, placed map[string]bool, err error) {
	rows, err := s.Store.R.QueryContext(ctx, `SELECT json_extract(s.json,'$.quest_id'), s.status, COALESCE(json_extract(s.json,'$.placed'), '[]'),
		(SELECT COUNT(*) FROM answers a WHERE a.session_id = s.id AND a.outcome = ?)
		FROM sessions s WHERE s.child_id = ? AND s.world_id = ? AND json_extract(s.json,'$.quest_id') IS NOT NULL`, string(engine.Correct), childID, world)
	if err != nil {
		return nil, nil, nil, err
	}
	defer rows.Close()
	stars, started, placed = map[string]int{}, map[string]bool{}, map[string]bool{}
	for rows.Next() {
		var id, status, placedJSON string
		var n int
		if err := rows.Scan(&id, &status, &placedJSON, &n); err != nil {
			return nil, nil, nil, err
		}
		var ids []string
		_ = json.Unmarshal([]byte(placedJSON), &ids)
		for _, p := range ids {
			placed[p] = true
		}
		started[id] = true
		if status == "completed" {
			stars[id] = max(stars[id], min(n, 5))
		}
	}
	return stars, started, placed, rows.Err()
}

// trackStates lists the quests a child of this grade sees on a track world: the own grade first in ord, then the
// earlier grades (replay, never locked). Nil when the world has no track quest for this grade, so the caller keeps the old rules.
func (s *Server) trackStates(ctx context.Context, childID, world string, grade int, quests []contentdb.QuestRow, prof *engine.Profile, qt appconfig.QuestTrack, now time.Time) ([]trackState, error) {
	var mine []contentdb.QuestRow
	for _, q := range quests {
		if q.InTrack() && q.Grade <= grade {
			mine = append(mine, q)
		}
	}
	if len(mine) == 0 {
		return nil, nil
	}
	cfg := s.plConfig(ctx)
	stars, started, stored, err := s.questStars(ctx, childID, world)
	if err != nil {
		return nil, err
	}
	// Placement is decided once, when the child enters the grade (no quest of the grade started yet), then it is read back
	// from the "placed" list every quest session stores: more practice never opens a quest by level behind the child's back.
	fresh := !slices.ContainsFunc(mine, func(q contentdb.QuestRow) bool { return q.Grade == grade && started[q.ID] })
	slices.SortStableFunc(mine, func(a, b contentdb.QuestRow) int {
		if a.Grade != b.Grade {
			return a.Grade - b.Grade
		}
		return a.Ord - b.Ord
	})
	done := map[string]bool{}
	byID := map[string]trackState{}
	var own, earlier []trackState
	for i, q := range mine {
		ts := trackState{quest: q, stars: stars[q.ID]}
		completed := ts.stars >= qt.MinCorrect
		reqDone := true
		switch {
		case q.Requires != "":
			reqDone = done[q.Requires]
		case i > 0 && mine[i-1].Grade == q.Grade:
			reqDone = done[mine[i-1].ID]
		}
		if q.Grade < grade {
			reqDone = true // earlier grades are only replayed: never locked
		}
		lastOfGrade := i+1 == len(mine) || mine[i+1].Grade != q.Grade
		switch {
		case completed:
			ts.state = api.NodeStateMastered
		case reqDone && q.Grade == grade && (stored[q.ID] || fresh && s.placed(cfg, prof, q, lastOfGrade, now)):
			ts.state, ts.byLevel = api.NodeStateMastered, true
		case !reqDone:
			ts.state, ts.locked = api.NodeStateLocked, true
		case ts.stars > 0 || started[q.ID]:
			ts.state = api.NodeStateInProgress
		default:
			ts.state = api.NodeStateAvailable
		}
		done[q.ID] = ts.done()
		byID[q.ID] = ts
		if q.Grade == grade {
			own = append(own, ts)
		} else {
			earlier = append(earlier, ts)
		}
	}
	slices.SortStableFunc(earlier, func(a, b trackState) int { return b.quest.Grade - a.quest.Grade }) // the year just before first
	return append(own, earlier...), nil
}

// placed reports whether a practised child's level is above the quest: the band top is at or below the target
// difficulty. The last quest of the grade also needs the placement mastery. An unpractised skill never places
// (the grade prior only sets the target of the picker), so a new child always starts at quest 1.
func (s *Server) placed(cfg appconfig.Platform, prof *engine.Profile, q contentdb.QuestRow, lastOfGrade bool, now time.Time) bool {
	m, seen := s.questMastery(cfg, prof, q, now)
	if !seen || q.Band[1] > contentdb.TargetDifficulty(m) {
		return false
	}
	return !lastOfGrade || m >= cfg.QuestTrack.PlacementMastery
}

// chooseQuest resolves the quest of a StartSession on a track world: the given quest_id, else the first open quest
// with the given skill, else the current quest (first not done, then the first one to replay). A nil quest with no
// error means the world has no track for this grade and the old rules apply.
func (s *Server) chooseQuest(ctx context.Context, childID, world string, grade int, body api.StartSessionRequest, prof *engine.Profile, qt appconfig.QuestTrack, now time.Time) (q *contentdb.QuestRow, placed []string, err error) {
	quests, qerr := s.Content.Quests(ctx, s.Store.R, world)
	if qerr != nil {
		return nil, nil, s.plInternalErr(ctx, "list quests", qerr)
	}
	list, terr := s.trackStates(ctx, childID, world, grade, quests, prof, qt, now)
	if terr != nil {
		return nil, nil, s.plInternalErr(ctx, "quest progress", terr)
	}
	if len(list) == 0 {
		return nil, nil, nil
	}
	for _, t := range list {
		if t.byLevel {
			placed = append(placed, t.quest.ID)
		}
	}
	locked := httpapi.Validation(plField("quest_id", "locked: "+string(api.PreviousQuest)))
	switch {
	case body.QuestId != nil:
		i := slices.IndexFunc(list, func(t trackState) bool { return t.quest.ID == *body.QuestId })
		if i < 0 {
			return nil, nil, httpapi.Validation(plField("quest_id", "unknown or not available yet"))
		}
		if list[i].locked {
			return nil, nil, locked
		}
		return &list[i].quest, placed, nil
	case body.SkillId != nil:
		found := false
		for _, t := range list {
			if t.quest.Skill == *body.SkillId {
				if !t.locked {
					return &t.quest, placed, nil
				}
				found = true
			}
		}
		if found {
			return nil, nil, locked
		}
		return nil, nil, nil
	}
	for _, t := range list {
		if t.quest.Grade == grade && !t.locked && !t.done() {
			return &t.quest, placed, nil
		}
	}
	return &list[0].quest, placed, nil
}

// pickInBand serves the next question of a quest session: only this quest, its grade and its band, the target difficulty
// (from mastery) clamped to the band, never seen first (closest to the target, another shape than the last beat), then
// the one seen longest ago. Nothing outside the band is ever served: a missing question is a 409, not a wrong level.
func (s *Server) pickInBand(ctx context.Context, tx *sql.Tx, sessionID, childID, world, questID, avoidShape string) (id, shape string, err error) {
	quests, err := s.Content.Quests(ctx, tx, world)
	if err != nil {
		return "", "", err
	}
	qi := slices.IndexFunc(quests, func(q contentdb.QuestRow) bool { return q.ID == questID })
	if qi < 0 || !quests[qi].InTrack() {
		return "", "", plConflict("no_question_available", "No question is available for this chapter yet.")
	}
	q := quests[qi]
	lo, hi := q.Band[0], q.Band[1]
	sceneOnly := ""
	if sceneOnlyWorld(s.plConfig(ctx), world) {
		sceneOnly = ` AND COALESCE(b.scene, '') <> ''`
	}
	rows, err := tx.QueryContext(ctx, `SELECT b.id, b.version, b.type, b.grade, b.difficulty, COALESCE(json_extract(b.content_json, '$.style'), ''), b.skill_id,
		COALESCE((SELECT MAX(cq.served_at) FROM questions sq JOIN child_questions cq ON cq.question_id = sq.id WHERE sq.bank_id = b.id AND cq.child_id = ?), ''),
		EXISTS(SELECT 1 FROM questions sq JOIN beats be ON be.question_id = sq.id WHERE sq.bank_id = b.id AND be.session_id = ?)
		FROM bank_questions b WHERE b.world_id = ? AND b.quest_id = ? AND b.status = 'published' AND b.grade = ? AND b.difficulty BETWEEN ? AND ?`+sceneOnly+` ORDER BY b.id`,
		childID, sessionID, world, q.ID, q.Grade, lo, hi)
	if err != nil {
		return "", "", err
	}
	var all []sceneRow
	for rows.Next() {
		var r sceneRow
		if err := rows.Scan(&r.ID, &r.Version, &r.Type, &r.Grade, &r.Difficulty, &r.Style, &r.skill, &r.servedAt, &r.inSession); err != nil {
			rows.Close()
			return "", "", err
		}
		if sceneOnly == "" || approvedScenes[r.ID] {
			all = append(all, r)
		}
	}
	if err := rows.Close(); err != nil {
		return "", "", err
	}
	prof, err := s.profileFrom(ctx, tx, childID)
	if err != nil {
		return "", "", err
	}
	m, _ := s.questMastery(s.plConfig(ctx), prof, q, s.game().now())
	target := min(max(contentdb.TargetDifficulty(m), lo), hi)
	var fresh []contentdb.Candidate
	for _, r := range all {
		if r.servedAt == "" {
			fresh = append(fresh, r.Candidate)
		}
	}
	now := plTS(s.game().now())
	if best, ok := contentdb.Rank(fresh, childID, avoidShape, target, q.Grade); ok {
		if id, shape, err = s.serveBank(ctx, tx, best.ID, best.Version, q.Skill); err != nil {
			return "", "", err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO child_questions (child_id, question_id, served_at) VALUES (?, ?, ?)`, childID, id, now); err != nil {
			return "", "", err
		}
		_, err = tx.ExecContext(ctx, `UPDATE questions SET served_count = served_count + 1 WHERE id = ?`, id)
		return id, shape, err
	}
	// everything in the band was seen: the one seen longest ago, preferably not in this chapter and not the last shape
	var old []sceneRow
	for _, r := range all {
		if !r.inSession {
			old = append(old, r)
		}
	}
	if len(old) == 0 {
		old = all
	}
	if len(old) == 0 {
		return "", "", plConflict("no_question_available", "No question is available for this chapter yet.")
	}
	best := slices.MinFunc(old, func(a, b sceneRow) int {
		if x, y := a.Type == avoidShape, b.Type == avoidShape; x != y {
			if x {
				return 1
			}
			return -1
		}
		switch {
		case a.servedAt < b.servedAt:
			return -1
		case a.servedAt > b.servedAt:
			return 1
		}
		return 0
	})
	if err = tx.QueryRowContext(ctx, `SELECT q.id, q.shape FROM questions q JOIN child_questions cq ON cq.question_id = q.id
		WHERE q.bank_id = ? AND cq.child_id = ? ORDER BY cq.served_at DESC LIMIT 1`, best.ID, childID).Scan(&id, &shape); err != nil {
		return "", "", err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE child_questions SET served_at = ? WHERE child_id = ? AND question_id = ?`, now, childID, id); err != nil {
		return "", "", err
	}
	_, err = tx.ExecContext(ctx, `UPDATE questions SET served_count = served_count + 1 WHERE id = ?`, id)
	return id, shape, err
}
