package seedload

import (
	"testing"

	"github.com/Perrin-Nj/numerix-api/internal/content"
	"github.com/Perrin-Nj/numerix-api/internal/engine"
)

// seedDir is the repository's seed directory, seen from this package.
const seedDir = "../../seed"

func TestSeedFilesValidate(t *testing.T) {
	g, err := engine.LoadGraph()
	if err != nil {
		t.Fatal(err)
	}
	f, err := Read(seedDir, ReadOptions{}) // with the real assets, so every picture reference is checked
	if err != nil {
		t.Fatal(err)
	}
	issues := f.Validate(g)
	for _, is := range issues {
		if is.Warning {
			t.Logf("%s", is)
		}
	}
	for _, is := range content.Errors(issues) {
		t.Errorf("%s", is)
	}
}

// A draft world is ramp-checked once it carries published grade 5 or 6 questions, and only then.
func TestDraftWorldRampOnlyWithUpperGrades(t *testing.T) {
	g, err := engine.LoadGraph()
	if err != nil {
		t.Fatal(err)
	}
	f, err := Read(seedDir, ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	draft := map[string]bool{}
	for _, w := range f.Worlds {
		draft[w.ID] = w.Status == content.StatusDraft
	}
	var qf *QuestionFile
	for i := range f.QuestionFiles {
		c := &f.QuestionFiles[i]
		if draft[c.World] && len(c.Questions) > 0 && c.Questions[0].Status == content.StatusPublished {
			qf = c
			break
		}
	}
	if qf == nil {
		t.Skip("no draft world with published questions")
	}
	hasRamp := func() bool {
		for _, is := range f.Validate(g) {
			if is.Code == "ramp_grade" || is.Code == "ramp_quest" {
				return true
			}
		}
		return false
	}
	orig := qf.Questions
	defer func() { qf.Questions = orig }()
	var mod []*content.Question
	for _, q := range orig {
		c := *q
		c.Grade, c.Difficulty = 4, 3
		mod = append(mod, &c)
	}
	qf.Questions = mod
	if hasRamp() {
		t.Fatal("draft world without grade 5/6 content must not be ramp-checked")
	}
	up := *mod[0]
	up.Grade, up.Difficulty = 5, 1
	qf.Questions = append(append([]*content.Question{}, mod...), &up)
	if !hasRamp() {
		t.Fatal("draft world with an easier grade 5 must fail the ramp")
	}
}
