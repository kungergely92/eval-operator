package verify

import "testing"

// stubLanguage records which Language method Assemble called.
type stubLanguage struct{ called string }

func (s *stubLanguage) Name() string { return "stub" }

func (s *stubLanguage) InsertBody(problem, body string) (string, *Result, error) {
	s.called = "InsertBody"
	return problem + body, nil, nil
}

func (s *stubLanguage) CheckProofOnly(problem, answer string) (string, bool) {
	s.called = "CheckProofOnly"
	return "code changed", answer == problem
}

func TestAssemble_DispatchesOnTask(t *testing.T) {
	lang := &stubLanguage{}
	if src, _, _ := Assemble(lang, TaskImplement, "p", "b"); lang.called != "InsertBody" || src != "pb" {
		t.Errorf("Implement: called %q, src %q", lang.called, src)
	}

	lang = &stubLanguage{}
	src, verdict, err := Assemble(lang, TaskCompleteProof, "p", "p")
	if lang.called != "CheckProofOnly" || src != "p" || verdict != nil || err != nil {
		t.Errorf("CompleteProof, unchanged: called %q, src %q, verdict %v, err %v", lang.called, src, verdict, err)
	}
	_, verdict, _ = Assemble(lang, TaskCompleteProof, "p", "changed")
	if verdict == nil || verdict.Verdict != Rejected || verdict.Reason != "code changed" {
		t.Errorf("CompleteProof, changed: verdict = %+v, want Rejected", verdict)
	}

	if _, _, err := Assemble(lang, "Translate", "p", "a"); err == nil {
		t.Errorf("unknown task: expected an error")
	}
}
