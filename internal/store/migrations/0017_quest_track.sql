-- 0017 quest track (spec 004), additive. One nullable JSON column {grade, band:[lo,hi], requires} on the quest row:
-- NULL for every existing quest, so nothing changes until a seed record carries the fields.
-- Rollback (SQLite 3.35+): ALTER TABLE world_quests DROP COLUMN track_json;  (the column is only read when quest_track.worlds lists the world)
ALTER TABLE world_quests ADD COLUMN track_json TEXT;
