package catalogue

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func ptr[T any](v T) *T { return &v }

// validProgram is a complete program that breaks no rule.
func validProgram() Details {
	return Details{
		Name: "Diploma of Business", ProgramType: "nat_accredited_qual", LevelOfEducation: "dip",
		NominalHours: ptr(1200), FieldOfEducation: "0803", OccupationIdentifier: "511111", Vocational: ptr(true), Active: true,
	}
}

func validSubject() Details {
	return Details{Name: "Manage business resources", NominalHours: ptr(60), FieldOfEducation: "080301", Vocational: ptr(true), Active: true}
}

func TestValidateAcceptsCompleteProducts(t *testing.T) {
	t.Parallel()

	if err := validate(KindProgram, "BSB50120", validProgram()); err != nil {
		t.Errorf("program: %v", err)
	}

	if err := validate(KindSubject, "BSBOPS501", validSubject()); err != nil {
		t.Errorf("subject: %v", err)
	}

	// Only the name (and, for a program, the hours) are needed to save.
	if err := validate(KindSubject, "C100MOD007", Details{Name: "Basic numeracy 1"}); err != nil {
		t.Errorf("minimal subject: %v", err)
	}

	if err := validate(KindProgram, "LOCAL1", Details{Name: "Forklift refresher", NominalHours: ptr(0)}); err != nil {
		t.Errorf("minimal program with 0 hours: %v", err)
	}

	// Limits are inclusive.
	if err := validate(KindProgram, strings.Repeat("A", 25), Details{Name: strings.Repeat("é", 100), NominalHours: ptr(6000)}); err != nil {
		t.Errorf("limits: %v", err)
	}
}

// TestValidateRules checks each rule of the VET Information Standard that
// is enforced on save: the change breaks it, and the error names the field
// (and the rule, where the standard has one).
func TestValidateRules(t *testing.T) {
	t.Parallel()

	tests := []struct {
		rule   string
		kind   Kind
		ref    string
		change func(*Details)
		field  string
	}{
		{"BRDG00044", KindProgram, "", func(*Details) {}, fieldReference},
		{"", KindProgram, strings.Repeat("A", 26), func(*Details) {}, fieldReference},
		{"", KindProgram, "BSB-50120", func(*Details) {}, fieldReference},
		{"", KindProgram, "X';DROP", func(*Details) {}, fieldReference},
		{"BRDE00016", KindSubject, "", func(*Details) {}, fieldReference},
		{"", KindProgram, "BSB50120", func(d *Details) { d.Name = "" }, fieldName},
		{"", KindProgram, "BSB50120", func(d *Details) { d.Name = strings.Repeat("x", 101) }, fieldName},
		{"", KindProgram, "BSB50120", func(d *Details) { d.Name = "a\x00b" }, fieldName},
		{"", KindProgram, "BSB50120", func(d *Details) { d.ProgramType = "course" }, fieldProgramType},
		{"", KindProgram, "BSB50120", func(d *Details) { d.LevelOfEducation = "cert_v" }, fieldLevel},
		{"BRDG00026", KindProgram, "BSB50120", func(d *Details) { d.NominalHours = nil }, fieldHours},
		{"", KindProgram, "BSB50120", func(d *Details) { d.NominalHours = ptr(-1) }, fieldHours},
		{"BRDG00089", KindProgram, "BSB50120", func(d *Details) { d.NominalHours = ptr(6001) }, fieldHours},
		{"BRDG00025", KindSubject, "BSBOPS501", func(d *Details) { d.NominalHours = ptr(1501) }, fieldHours},
		{"BRDE00036", KindProgram, "BSB50120", func(d *Details) { d.FieldOfEducation = "080301" }, fieldFoE},
		{"BRDE00035", KindSubject, "BSBOPS501", func(d *Details) { d.FieldOfEducation = "0803" }, fieldFoE},
		{"BRDE00014", KindProgram, "BSB50120", func(d *Details) { d.OccupationIdentifier = "9999999" }, fieldOccupation},
		{"BRDE00014", KindProgram, "BSB50120", func(d *Details) { d.OccupationIdentifier = "GEN21" }, fieldOccupation},
		{"BRDG00028", KindProgram, "BSB50120", func(d *Details) { d.OccupationIdentifier = "NONVET" }, fieldOccupation},
		{"BRDG00099", KindProgram, "BSB50120", func(d *Details) {
			d.Vocational, d.LevelOfEducation, d.ProgramType = ptr(false), "other_non_award", "other_program"
		}, fieldOccupation},
		{"BRDG00086", KindProgram, "LOCAL1", func(d *Details) { d.ProgramType = "other_program" }, fieldLevel},
		{"BRDG00087", KindProgram, "HQ1", func(d *Details) { d.ProgramType, d.LevelOfEducation = "higher_qual_self_acc", "cert_iv" }, fieldLevel},
		{"BRDG00088", KindProgram, "BSB50120", func(d *Details) { d.Vocational, d.OccupationIdentifier = ptr(false), "NONVET" }, fieldVocational},
		{"", KindSubject, "BSBOPS501", func(d *Details) { d.ProgramType = "nat_accredited_qual" }, fieldProgramType},
		{"", KindSubject, "BSBOPS501", func(d *Details) { d.OccupationIdentifier = "511111" }, fieldOccupation},
		{"", "course", "BSB50120", func(*Details) {}, fieldKind},
	}

	for _, tt := range tests {
		name := tt.rule + " " + tt.field
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			d := validProgram()
			if tt.kind == KindSubject {
				d = validSubject()
			}

			tt.change(&d)

			err := validate(tt.kind, tt.ref, d.normalise())

			var verr *ValidationError
			if !errors.As(err, &verr) || verr.Fields[tt.field] == "" {
				t.Fatalf("validate() = %v, want a problem with %s", err, tt.field)
			}

			if tt.rule != "" && !strings.Contains(verr.Fields[tt.field], tt.rule) {
				t.Errorf("message %q does not name rule %s", verr.Fields[tt.field], tt.rule)
			}
		})
	}
}

func TestValidateCombinationsThatPass(t *testing.T) {
	t.Parallel()

	for name, change := range map[string]func(*Details){
		"not vocational with NONVET": func(d *Details) {
			d.Vocational, d.OccupationIdentifier, d.ProgramType, d.LevelOfEducation = ptr(false), "NONVET", "other_program", "edu_nec"
		},
		"other program at Year 12":       func(d *Details) { d.ProgramType, d.LevelOfEducation = "other_program", "yr_12" },
		"higher-level qual at grad dip":  func(d *Details) { d.ProgramType, d.LevelOfEducation = "higher_qual_self_acc", "grad_dip" },
		"GEN19 occupation":               func(d *Details) { d.OccupationIdentifier = "GEN19" },
		"occupation at a higher level":   func(d *Details) { d.OccupationIdentifier = "5" },
		"vocational unknown, NONVET set": func(d *Details) { d.Vocational, d.OccupationIdentifier, d.LevelOfEducation = nil, "NONVET", "" },
	} {
		d := validProgram()
		change(&d)

		if err := validate(KindProgram, "BSB50120", d); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestNormalise(t *testing.T) {
	t.Parallel()

	d := Details{Name: "  Diploma   of\tBusiness ", OccupationIdentifier: " nonvet ", FieldOfEducation: " 0803 "}.normalise()
	if d.Name != "Diploma of Business" || d.OccupationIdentifier != "NONVET" || d.FieldOfEducation != "0803" {
		t.Errorf("normalise = %+v", d)
	}

	if got := NormaliseReferenceNumber("  c100Mod007 "); got != "c100Mod007" {
		t.Errorf("reference number = %q: its case must be kept", got)
	}
}

func rulesOf(cs []Check) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.Rule + ":" + string(c.Severity)
	}

	return out
}

func TestChecks(t *testing.T) {
	t.Parallel()

	if got := Checks(Product{Kind: KindProgram, Details: validProgram()}); len(got) != 0 {
		t.Errorf("complete program: %v", rulesOf(got))
	}

	if got := Checks(Product{Kind: KindSubject, Details: validSubject()}); len(got) != 0 {
		t.Errorf("complete subject: %v", rulesOf(got))
	}

	minimal := Checks(Product{Kind: KindProgram, Details: Details{Name: "x", NominalHours: ptr(10)}})
	want := []string{
		"BRDG00045:needed_unless_listed", "BRDG00085:needed_unless_listed", "BRDG00084:needed_unless_listed",
		"BRDG00029:needed_unless_listed", "BRDG00091:needed_unless_listed",
	}
	if !slices.Equal(rulesOf(minimal), want) {
		t.Errorf("minimal program: %v, want %v", rulesOf(minimal), want)
	}

	subject := Checks(Product{Kind: KindSubject, Details: Details{Name: "x"}})
	want = []string{"BRDG00027:needed_unless_listed", "BRDG00167:needed_unless_listed", "BRDG00168:needed_unless_listed"}
	if !slices.Equal(rulesOf(subject), want) {
		t.Errorf("minimal subject: %v, want %v", rulesOf(subject), want)
	}

	long := validProgram()
	long.NominalHours = ptr(3000)
	long.ProgramType, long.LevelOfEducation, long.Vocational, long.OccupationIdentifier = "higher_qual_self_acc", "grad_dip", ptr(false), "NONVET"

	if got := rulesOf(Checks(Product{Kind: KindProgram, Details: long})); !slices.Equal(got, []string{"BRDG00090:warning", "BRDG00098:warning"}) {
		t.Errorf("warnings: %v", got)
	}

	heavy := validSubject()
	heavy.NominalHours = ptr(401)

	if got := rulesOf(Checks(Product{Kind: KindSubject, Details: heavy})); !slices.Equal(got, []string{"BRDQ00012:warning"}) {
		t.Errorf("subject over 400 hours: %v", got)
	}
}

func TestLikePatternEscapesWildcards(t *testing.T) {
	t.Parallel()

	for in, want := range map[string]string{
		"BSB":    `%BSB%`,
		"50%":    `%50\%%`,
		"a_b":    `%a\_b%`,
		`c:\x`:   `%c:\\x%`,
		"Dip of": `%Dip of%`,
	} {
		if got := likePattern(in); got != want {
			t.Errorf("likePattern(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCodeSetsMatchTheDatabase(t *testing.T) {
	t.Parallel()

	// The migration's CHECK constraints list the same values; this guards
	// the Go side against duplicates or blanks.
	for name, set := range map[string][]Option{"program types": ProgramTypes, "levels": LevelsOfEducation} {
		seen := map[string]bool{}

		for _, o := range set {
			if o.Value == "" || o.Label == "" || seen[o.Value] {
				t.Errorf("%s: bad or duplicate option %+v", name, o)
			}

			seen[o.Value] = true
		}
	}

	if len(ProgramTypes) != 6 || len(LevelsOfEducation) != 19 {
		t.Errorf("%d program types and %d levels; the standard has 6 and 19", len(ProgramTypes), len(LevelsOfEducation))
	}
}
