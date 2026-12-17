package ghclient_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/stand-sure-org/repokeel/internal/execx"
	"github.com/stand-sure-org/repokeel/internal/ghclient"
)

func TestListWorkflowFiles(t *testing.T) {
	ctx := context.Background()
	res, runErr := execx.Result{Stdout: `{"data":{"repository":{"object":{"entries":[
		{"name":"a.yml","type":"blob","object":{"text":"on: push","isBinary":false,"isTruncated":false}},
		{"name":"b.YAML","type":"blob","object":{"text":"partial","isTruncated":true}},
		{"name":"c.yaml","type":"blob","object":{"text":null,"isBinary":true}},
		{"name":"README.md","type":"blob","object":{"text":"hi"}},
		{"name":"dir.yml","type":"tree","object":{}}
	]}}}}`}, error(nil)
	fake := &execx.FakeRunner{Handler: func(context.Context, execx.Call) (execx.Result, error) { return res, runErr }}
	c := ghclient.New(fake)

	for _, bad := range [][2]string{{"../x", "demo"}, {"acme-org", "demo/x"}} {
		if _, err := c.ListWorkflowFiles(ctx, bad[0], bad[1]); err == nil {
			t.Errorf("ListWorkflowFiles(%q, %q) should have been rejected", bad[0], bad[1])
		}
	}
	if n := len(fake.SnapshotCalls()); n != 0 {
		t.Fatalf("expected no gh calls for invalid input, got %d", n)
	}

	got, err := c.ListWorkflowFiles(ctx, "acme-org", "demo")
	if err != nil {
		t.Fatal(err)
	}
	want := []ghclient.WorkflowFile{
		{Path: ".github/workflows/a.yml", Text: "on: push"},
		{Path: ".github/workflows/b.YAML", Unreadable: "truncated by GitHub"},
		{Path: ".github/workflows/c.yaml", Unreadable: "no text content"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}

	// Names travel as GraphQL variables, never interpolated into the query.
	var body struct {
		Variables map[string]string `json:"variables"`
	}
	if err := json.Unmarshal([]byte(fake.SnapshotCalls()[0].Stdin), &body); err != nil {
		t.Fatal(err)
	}
	if body.Variables["owner"] != "acme-org" || body.Variables["name"] != "demo" {
		t.Fatalf("unexpected variables: %v", body.Variables)
	}

	res = execx.Result{Stdout: `{"data":{"repository":{"object":null}}}`}
	if got, err := c.ListWorkflowFiles(ctx, "acme-org", "demo"); err != nil || len(got) != 0 {
		t.Fatalf("missing directory: got %v, %v", got, err)
	}
	res = execx.Result{Stdout: `{"data":{"repository":null}}`}
	if _, err := c.ListWorkflowFiles(ctx, "acme-org", "demo"); err == nil {
		t.Fatal("expected an error for a null repository")
	}
	res, runErr = execx.Result{ExitCode: 1, Stderr: "gh: Could not resolve to a Repository"}, errors.New("exit 1")
	if _, err := c.ListWorkflowFiles(ctx, "acme-org", "demo"); err == nil {
		t.Fatal("expected an error when gh fails")
	}
}
