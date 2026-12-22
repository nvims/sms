package catalogue

import (
	"errors"
	"strings"
	"testing"
)

func TestNewProductValidate(t *testing.T) {
	t.Parallel()

	n, err := NewProduct{Code: "  bsb50120 ", Title: "  Diploma   of\tBusiness ", Kind: KindQualification}.validate()
	if err != nil {
		t.Fatalf("validate() error = %v", err)
	}

	if n.Code != "BSB50120" || n.Title != "Diploma of Business" {
		t.Errorf("normalised to %q %q", n.Code, n.Title)
	}

	tests := []struct {
		name  string
		in    NewProduct
		field string
	}{
		{"short code", NewProduct{Code: "AB", Title: "T", Kind: KindUnit}, "code"},
		{"long code", NewProduct{Code: "ABCDEFGHIJKLM", Title: "T", Kind: KindUnit}, "code"},
		{"punctuation in code", NewProduct{Code: "BSB-501", Title: "T", Kind: KindUnit}, "code"},
		{"SQL in code", NewProduct{Code: "X';DROP", Title: "T", Kind: KindUnit}, "code"},
		{"empty title", NewProduct{Code: "BSBOPS501", Title: "   ", Kind: KindUnit}, "title"},
		{"control character", NewProduct{Code: "BSBOPS501", Title: "a\x00b", Kind: KindUnit}, "title"},
		{"long title", NewProduct{Code: "BSBOPS501", Title: strings.Repeat("x", 201), Kind: KindUnit}, "title"},
		{"unknown kind", NewProduct{Code: "BSBOPS501", Title: "T", Kind: "course"}, "kind"},
		{"no kind", NewProduct{Code: "BSBOPS501", Title: "T"}, "kind"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := tt.in.validate()

			var verr *ValidationError
			if !errors.As(err, &verr) || verr.Fields[tt.field] == "" {
				t.Errorf("validate() = %v, want a problem with %s", err, tt.field)
			}
		})
	}

	if _, err := (NewProduct{Code: "BSBOPS501", Title: strings.Repeat("é", 200), Kind: KindUnit}).validate(); err != nil {
		t.Errorf("200-character title rejected: %v", err)
	}
}

func TestChangesApply(t *testing.T) {
	t.Parallel()

	cur := Product{Code: "BSB50120", Title: "Diploma of Business", Kind: KindQualification, Active: true}
	title, inactive, active := " Diploma  of Business ", false, true

	if _, changed, err := (Changes{Title: &title, Active: &active}).apply(cur); err != nil || len(changed) != 0 {
		t.Errorf("same values: changed %v, err %v; want nothing changed", changed, err)
	}

	newTitle := "Diploma of Business Operations"

	next, changed, err := Changes{Title: &newTitle, Active: &inactive}.apply(cur)
	if err != nil || next.Title != newTitle || next.Active || strings.Join(changed, ",") != "title,active" {
		t.Errorf("apply = %+v, %v, %v", next, changed, err)
	}

	if next.Code != cur.Code || next.Kind != cur.Kind {
		t.Error("apply changed the code or kind")
	}

	empty := ""
	if _, _, err := (Changes{Title: &empty}).apply(cur); err == nil {
		t.Error("empty title accepted")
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

func TestKinds(t *testing.T) {
	t.Parallel()

	for _, k := range Kinds() {
		if !k.Valid() || k.Label() == string(k) {
			t.Errorf("kind %q: valid %t, label %q", k, k.Valid(), k.Label())
		}
	}

	if Kind("course").Valid() || KindUnit.HasUnits() || !KindSkillSet.HasUnits() || !KindQualification.HasUnits() {
		t.Error("Kind methods are wrong")
	}
}
