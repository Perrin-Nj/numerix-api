# Quest track: contract changes needed (spec 004, phase 1 API)

The OpenAPI contract lives in the web repo (`contracts/openapi.yaml`, `contracts/openapi.admin.yaml`) and was NOT edited from this branch.
All changes are additive and optional, so an older web client keeps working. To let the API compile, `api/api.gen.go` and
`api/openapi30.yaml` carry the same additions by hand (`bash scripts/gen.sh` will reproduce them once the web contract has the snippets below).

## contracts/openapi.yaml

### 1. `JourneyNode.locked_reason`: new value `previous_quest`

```yaml
        locked_reason:
          type: string
          enum: [prerequisites, grade, previous_quest]
          description: |
            Present only when `state` is `locked`. `prerequisites`: earlier chapters first. `grade`: ... (unchanged).
            `previous_quest`: the quest before it in the track is not finished yet (worlds listed in
            `quest_track.worlds` only). The client shows a soft locked node with a plain reason, never an error.
```

### 1b. `JourneyNode.grade` (new, optional)

```yaml
        grade:
          type: integer
          minimum: 1
          maximum: 6
          description: |
            School year of the node's quest, present when the quest is on the quest track or serves a single school year.
            Absent for skills played through a generator only. The client groups nodes by it.
```

(Insert it after `label`; oapi-codegen sorts the generated fields and enum constants alphabetically, so run `bash scripts/gen.sh` rather than hand editing `api.gen.go`.)

### 2. `JourneyQuest`: optional `grade`, `stars`, `done_by_level`

```yaml
    JourneyQuest:
      properties:
        grade:
          type: integer
          description: School year of the quest on a quest track.
        stars:
          type: integer
          minimum: 0
          maximum: 5
          description: Best first-try correct count (0 to 5) of a completed chapter of this quest.
        done_by_level:
          type: boolean
          description: True when placement opened the quest as done because the child's level is above its band; it stays replayable.
```

On a track world `JourneyNode.state` is `mastered` for a finished quest (also when `done_by_level`), `in_progress` for a started one,
`available` for the next open one and `locked` (reason `previous_quest`) for the rest. Nodes are the child's grade in `ord` order,
then the earlier grades (replay, never locked). `current_skill_id` is the skill of the first open quest of the grade.

### 3. `StartSessionRequest.quest_id` and the 422

```yaml
    StartSessionRequest:
      properties:
        quest_id:
          type: string
          description: |
            Optional. Play a quest of the quest track. Ignored for a world that is not listed in `quest_track.worlds`
            (today's behaviour). Without `quest_id` on a track world the server plays the child's current quest
            (or the first open quest of `skill_id` when given).
```

`POST /children/{childId}/sessions`, response `422` (already documented as `validation_failed`): for a locked quest the body is a
`validation_failed` problem with the field error `{field: "quest_id", message: "locked: previous_quest"}` (same shape as the existing
`skill_id` / `locked: prerequisites` case). An unknown quest, or one of a later grade, answers `{field: "quest_id", message: "unknown or not available yet"}`.

## contracts/openapi.admin.yaml

### 4. Platform config: `quest_track`

`GET|PUT /appconfig/platform` (and the legacy `/config`) gain one object. Defaults are in the API (`Worlds` empty = today's behaviour,
rollback is clearing it):

```yaml
        quest_track:
          type: object
          description: Quest-by-quest progression (spec 004). Empty `worlds` (default) keeps every world as it is today.
          properties:
            worlds:
              type: array
              items: { type: string }
              default: []
            min_correct:
              type: integer
              minimum: 1
              maximum: 5
              default: 3
              description: First-try correct answers of 5 that finish a quest.
            placement_mastery:
              type: number
              minimum: 0
              maximum: 1
              default: 0.7
              description: Mastery that lets a child skip the last quest of the own grade.
            bands:
              type: object
              description: Default band [lo, hi] of quest 1 to 4 per grade "1".."6" (the seed bands are authoritative; the validator compares).
              additionalProperties:
                type: array
                items: { type: array, items: { type: integer, minimum: 1, maximum: 5 }, minItems: 2, maxItems: 2 }
              default:
                "1": [[1,2],[2,3],[3,4],[4,5]]
                "2": [[1,3],[2,3],[3,4],[4,5]]
                "3": [[2,3],[2,4],[3,4],[4,5]]
                "4": [[2,4],[3,4],[3,5],[4,5]]
```

A bad value answers `422` with `invalid config quest_track...` (same as the other platform fields).

### 5. Quest records: `grade`, `band`, `requires` (read only for now)

`GET /quests` items (and the quest object the content list returns) now carry, only for quests on a track:

```yaml
        grade:    { type: integer, minimum: 1, maximum: 6 }
        band:     { type: array, items: { type: integer, minimum: 1, maximum: 5 }, minItems: 2, maxItems: 2 }
        requires: { type: string, description: "Quest id that must be finished first; default the previous ord of the same grade." }
```

`PUT /quests/{id}` keeps these fields untouched; editing them from the admin (FR-010, task T015) is a later change.

### 6. Seed validation issue codes

New codes in the validate/import issue lists (errors for worlds in `quest_track.worlds`, warnings otherwise):
`quest_track_ord`, `quest_band_order`, `quest_grade_start`, `quest_requires`, `quest_min_bank`, `question_band`, `grade_floor`, `world_min_approved`.

## Seed file (not a contract, for the content side)

`seed/quests.json` quest records may add `"grade": 1..6`, `"band": [lo, hi]`, `"requires": "<quest id>"`. Without `grade` a quest is
not on a track. Per `(world, grade)` the `ord` values are 1..4. `cmd/seed --quest-track-worlds=espace,echecs` makes the track rules errors
for those worlds (use the same list as `quest_track.worlds`).
