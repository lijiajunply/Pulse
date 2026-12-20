package registry

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type fixtureManifest struct {
	CatalogVersion string            `json:"catalog_version"`
	Now            string            `json:"now"`
	Fixtures       []fixtureManifestEntry `json:"fixtures"`
}

type fixtureManifestEntry struct {
	Name            string         `json:"name"`
	File            string         `json:"file"`
	Project         string         `json:"project"`
	Source          string         `json:"source"`
	Disabled        []string       `json:"disabled"`
	DeletedSubjects []string       `json:"deleted_subjects"`
	Expect          fixtureExpect  `json:"expect"`
}

type fixtureExpect struct {
	HTTPStatus int             `json:"http_status"`
	Code       string          `json:"code"`
	Field      string          `json:"field"`
	Accepted   int             `json:"accepted"`
	Duplicated int             `json:"duplicated"`
	Rejected   int             `json:"rejected"`
	Results    []fixtureResult `json:"results"`
}

type fixtureResult struct {
	Index  int    `json:"index"`
	Status string `json:"status"`
	Reason string `json:"reason"`
	Field  string `json:"field"`
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "packages/fixtures/v1/manifest.json")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("repo root not found from working directory")
		}
		dir = parent
	}
}

func TestGeneratedCatalogDigest(t *testing.T) {
	cat, err := LoadCatalog()
	if err != nil {
		t.Fatal(err)
	}
	if cat.CatalogVersion != CatalogVersion {
		t.Fatalf("catalog version mismatch: %s != %s", cat.CatalogVersion, CatalogVersion)
	}
	if len(CatalogDigest) != 64 {
		t.Fatalf("unexpected digest %q", CatalogDigest)
	}
}

func TestFixtures(t *testing.T) {
	root := repoRoot(t)
	base := filepath.Join(root, "packages/fixtures/v1")
	raw, err := os.ReadFile(filepath.Join(base, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest fixtureManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	now, err := time.Parse(time.RFC3339, manifest.Now)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.CatalogVersion != CatalogVersion {
		t.Fatalf("fixture catalog_version %s != generated %s", manifest.CatalogVersion, CatalogVersion)
	}
	for _, fx := range manifest.Fixtures {
		t.Run(fx.Name, func(t *testing.T) {
			body, err := os.ReadFile(filepath.Join(base, fx.File))
			if err != nil {
				t.Fatal(err)
			}
			v, err := NewValidator(fx.Project, SourceKind(fx.Source), now)
			if err != nil {
				t.Fatal(err)
			}
			if len(fx.Disabled) > 0 {
				v.State.DisabledEvents = map[string]bool{}
				for _, e := range fx.Disabled {
					v.State.DisabledEvents[e] = true
				}
			}
			if len(fx.DeletedSubjects) > 0 {
				v.State.DeletedSubjects = map[string]bool{}
				for _, s := range fx.DeletedSubjects {
					v.State.DeletedSubjects[s] = true
				}
			}

			parsed, envErr := v.ParseEnvelope(body)
			if fx.Expect.HTTPStatus >= 400 {
				if envErr == nil {
					t.Fatalf("expected envelope error %s, got parsed batch", fx.Expect.Code)
				}
				if envErr.Status != fx.Expect.HTTPStatus {
					t.Fatalf("status = %d, want %d", envErr.Status, fx.Expect.HTTPStatus)
				}
				if fx.Expect.Code != "" && envErr.Code != fx.Expect.Code {
					t.Fatalf("code = %q, want %q", envErr.Code, fx.Expect.Code)
				}
				if fx.Expect.Field != "" && envErr.Field != fx.Expect.Field {
					t.Fatalf("field = %q, want %q", envErr.Field, fx.Expect.Field)
				}
				return
			}
			if envErr != nil {
				t.Fatalf("unexpected envelope error: %+v", envErr)
			}
			res := v.ValidateEvents(parsed)
			if res.Accepted != fx.Expect.Accepted || res.Duplicated != fx.Expect.Duplicated || res.Rejected != fx.Expect.Rejected {
				t.Fatalf("counts accepted/dup/rej = %d/%d/%d, want %d/%d/%d\nresults: %+v",
					res.Accepted, res.Duplicated, res.Rejected,
					fx.Expect.Accepted, fx.Expect.Duplicated, fx.Expect.Rejected, res.Results)
			}
			if len(res.Results) != len(fx.Expect.Results) {
				t.Fatalf("results len = %d, want %d", len(res.Results), len(fx.Expect.Results))
			}
			for i, want := range fx.Expect.Results {
				got := res.Results[i]
				if got.Index != want.Index || got.Status != want.Status {
					t.Fatalf("result[%d] = %+v, want index=%d status=%s", i, got, want.Index, want.Status)
				}
				if want.Reason != "" && got.Reason != want.Reason {
					t.Fatalf("result[%d] reason = %q, want %q", i, got.Reason, want.Reason)
				}
				if want.Field != "" && got.Field != want.Field {
					t.Fatalf("result[%d] field = %q, want %q", i, got.Field, want.Field)
				}
			}
		})
	}
}

func TestDigestIgnoresTransportAndOrder(t *testing.T) {
	v, err := NewValidator("lumaris", SourceClient, time.Date(2026, 12, 19, 8, 0, 10, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	root := repoRoot(t)
	raw, err := os.ReadFile(filepath.Join(root, "packages/fixtures/v1/valid_batch.json"))
	if err != nil {
		t.Fatal(err)
	}
	b1, envErr := v.ParseEnvelope(raw)
	if envErr != nil {
		t.Fatal(envErr)
	}
	b2 := *b1
	b2.BatchID = "00000000-0000-4000-8000-000000000000"
	b2.SentAt = b1.SentAt.Add(-2 * time.Hour)
	d1, err := v.DigestWithContext(b1, b1.Events[0])
	if err != nil {
		t.Fatal(err)
	}
	d2, err := v.DigestWithContext(&b2, b2.Events[0])
	if err != nil {
		t.Fatal(err)
	}
	if d1 != d2 {
		t.Fatalf("digest changed across transport metadata: %s != %s", d1, d2)
	}
	// 事件身份不因批次拆分改变：同一事件放入另一批仍是同一 event_id 与内容摘要。
	b3 := *b1
	b3.Events = []ParsedEvent{b1.Events[0]}
	d3, err := v.DigestWithContext(&b3, b3.Events[0])
	if err != nil {
		t.Fatal(err)
	}
	if d1 != d3 {
		t.Fatal("digest changed across repacking")
	}
}

func TestBatchLimitsAndEnvelope(t *testing.T) {
	now := time.Date(2026, 12, 19, 8, 0, 10, 0, time.UTC)
	v, err := NewValidator("lumaris", SourceClient, now)
	if err != nil {
		t.Fatal(err)
	}
	// schema version unsupported
	_, envErr := v.ParseEnvelope([]byte(`{"schema_version":2,"batch_id":"5785ed35-672a-42f1-88df-d60ac390e9c8","sent_at":"2026-12-19T08:00:00Z","context":{},"events":[]}`))
	if envErr == nil || envErr.Code != ReasonUnsupported {
		t.Fatalf("want unsupported_version, got %+v", envErr)
	}
	// malformed JSON
	_, envErr = v.ParseEnvelope([]byte(`{`))
	if envErr == nil || envErr.Status != 400 || envErr.Code != ReasonInvalidJSON {
		t.Fatalf("want 400 invalid_json, got %+v", envErr)
	}
	// server must omit device
	sv, err := NewValidator("marketours", SourceServer, now)
	if err != nil {
		t.Fatal(err)
	}
	serverCtx := map[string]any{
		"schema_version": 1,
		"batch_id":       "00000000-0000-4000-8000-000000000001",
		"sent_at":        "2026-12-19T08:00:00Z",
		"context": map[string]any{
			"sdk": map[string]string{"name": "pulse_http", "version": "1.0.0"},
			"app": map[string]string{"version": "1", "build": "1"},
			"device": map[string]string{"platform": "ios"},
		},
		"events": []any{},
	}
	b, _ := json.Marshal(serverCtx)
	_, envErr = sv.ParseEnvelope(b)
	if envErr == nil || envErr.Code != ReasonForbiddenField || envErr.Field != "context.device" {
		t.Fatalf("want forbidden device for server, got %+v", envErr)
	}
}
