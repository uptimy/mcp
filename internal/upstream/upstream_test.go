package upstream

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPlanErrorsReadAsPlanErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"code":"FEATURE_NOT_AVAILABLE.400","error":"This feature is not available in your subscription"}`))
	}))
	defer srv.Close()
	err := New(srv.URL, srv.URL, srv.URL, srv.URL, srv.URL).Do(context.Background(), "upt_x", Reports, http.MethodGet, "/v1/api/reports/range", nil, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "higher plan") {
		t.Fatalf("got %v, want a plan error", err)
	}
	var e *Error
	if !errors.As(err, &e) || e.Code != "FEATURE_NOT_AVAILABLE.400" {
		t.Fatalf("code kept: %#v", err)
	}
}

// A scan takes longer than a normal call may, so it sets its own limit.
func TestDoWithinUsesItsOwnLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(50 * time.Millisecond)
		_, _ = w.Write([]byte(`{"data":{}}`))
	}))
	defer srv.Close()
	c := New(srv.URL, srv.URL, srv.URL, srv.URL, srv.URL)
	if err := c.DoWithin(context.Background(), time.Millisecond, "k", API, http.MethodGet, "/", nil, nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want the deadline", err)
	}
	if err := c.DoWithin(context.Background(), 10*time.Second, "k", API, http.MethodGet, "/", nil, nil, nil); err != nil {
		t.Errorf("err = %v", err)
	}
}
