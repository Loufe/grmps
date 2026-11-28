package write

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/testutil/writetest"
)

// TestSendRefusesAChangeNeitherCountedNorExempt checks that Send fails closed:
// a zero Change, an unknown exemption and another session's declaration send
// nothing.
func TestSendRefusesAChangeNeitherCountedNorExempt(t *testing.T) {
	sent := 0
	writer := writetest.Writer(t, func(w http.ResponseWriter, r *http.Request) {
		sent++
		w.WriteHeader(http.StatusOK)
	})
	session, other := testSession(t, writer), testSession(t, writer)
	foreign, err := other.Declare(1)
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]Change{"zero": {}, "unknown exemption": Exempt(exemptionEnd), "another session": foreign} {
		_, err := session.Send(t.Context(), change, gramps.Request{Method: http.MethodPost, Path: "notes/", Body: []byte(`{"text":{"string":"Synthetic"}}`)})
		if err == nil || MayHaveCommitted(err) || sent != 0 {
			t.Fatal(name, "change was sent", err, sent)
		}
	}
}

// TestDeclarationsBoundTheSessionsCountedSends checks the two structural
// bounds: a declaration of n permits at most n sends, and one session's
// declarations together stay within --max-record-changes.
func TestDeclarationsBoundTheSessionsCountedSends(t *testing.T) {
	sent := 0
	writer := writetest.Writer(t, func(w http.ResponseWriter, r *http.Request) {
		sent++
		w.WriteHeader(http.StatusOK)
	})
	session := limitedSession(t, writer, 2)
	change, err := session.Declare(1)
	if err != nil {
		t.Fatal(err)
	}
	request := gramps.Request{Method: http.MethodPost, Path: "notes/", Body: []byte(`{"text":{"string":"Synthetic"}}`)}
	if _, err := session.Send(t.Context(), change, request); err != nil || sent != 1 {
		t.Fatal("declared send refused", err, sent)
	}
	if _, err := session.Send(t.Context(), change, request); err == nil || MayHaveCommitted(err) || sent != 1 {
		t.Fatal("send beyond the declaration was sent", err, sent)
	}
	if _, err := session.RunBatch(t.Context(), change, []StepLabel{{Action: "create"}}, func(int) (Result, error) {
		t.Fatal("batch beyond its declaration ran")
		return Result{}, nil
	}); err == nil {
		t.Fatal("batch beyond its declaration accepted")
	}
	if _, err := session.Declare(1); err != nil {
		t.Fatal("declaration within the session's limit refused", err)
	}
	var domain *fault.Error
	if _, err := session.Declare(1); !errors.As(err, &domain) || domain.Code != fault.InvalidInputCode || !strings.Contains(err.Error(), "up to 1 more records after 2 already declared, exceeding --max-record-changes 2; these writes were not sent") {
		t.Fatal("declarations past the session's limit accepted", err)
	}
}
