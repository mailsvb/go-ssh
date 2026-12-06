package remotefs

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
)

// fakeExec answers every command with a fixed output.
type fakeExec struct {
	out   string
	err   error
	stdin string
}

func (f *fakeExec) Exec(_ context.Context, _ string, stdin io.Reader, stdout io.Writer) error {
	b, _ := io.ReadAll(stdin)
	f.stdin = string(b)
	io.WriteString(stdout, f.out)
	return f.err
}

func TestProbeParsesListing(t *testing.T) {
	out := "@pid 42\n@src shell\n@home /home/al\n@cwd /home/al/my dir\n@ls\n" +
		"f-zeta\x00dwsrc\x00fw.bashrc\x00xwrun.sh\x00L-linked\x00l-broken\x00fwwith\nnewline\x00f-über\x00T\x00"
	fe := &fakeExec{out: out}
	var early Result
	res, err := Probe(context.Background(), fe, Hint{PID: 7, Dir: "/it's"}, ModeList, func(r Result) { early = r })
	if err != nil {
		t.Fatal(err)
	}
	if early.Dir != "/home/al/my dir" || early.Listed {
		t.Errorf("onDir got %+v", early)
	}
	if res.PID != 42 || res.Source != SourceShell || res.Home != "/home/al" || !res.Listed || !res.Truncated {
		t.Errorf("res = %+v", res)
	}
	var names []string
	for _, e := range res.Entries {
		names = append(names, string(e.Kind)+e.Name)
	}
	want := []string{"Llinked", "dsrc", "f.bashrc", "lbroken", "xrun.sh", "fwith\nnewline", "fzeta", "füber"}
	if !slices.Equal(names, want) {
		t.Errorf("entries\n got %q\nwant %q", names, want)
	}
	var editable []string
	for _, e := range res.Entries {
		if e.Editable() {
			editable = append(editable, e.Name)
		}
	}
	if want := []string{".bashrc", "run.sh", "with\nnewline"}; !slices.Equal(editable, want) {
		t.Errorf("editable %q, want %q", editable, want)
	}
	for _, s := range []string{"GOSSH_PID='7'", `GOSSH_HINT='/it'\''s'`, "GOSSH_MODE=list"} {
		if !strings.Contains(fe.stdin, s) {
			t.Errorf("script lacks %q", s)
		}
	}
}

func TestProbeDirError(t *testing.T) {
	fe := &fakeExec{out: "@pid 1\n@src shell\n@home /root\n@cwd /root/x\n@err denied\n"}
	res, err := Probe(context.Background(), fe, Hint{}, ModeList, nil)
	var de *DirError
	if !errors.As(err, &de) || de.Dir != "/root/x" || res.Listed {
		t.Fatalf("err = %v res = %+v", err, res)
	}
}

func TestProbeExecError(t *testing.T) {
	boom := errors.New("sh: not found")
	_, err := Probe(context.Background(), &fakeExec{err: boom}, Hint{}, ModeList, nil)
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
}

func TestProbeEmptyAnswer(t *testing.T) {
	if _, err := Probe(context.Background(), &fakeExec{}, Hint{}, ModeCWD, nil); err == nil {
		t.Fatal("want error")
	}
}

func TestProbeRootShell(t *testing.T) {
	fe := &fakeExec{out: "@root 1\n@rpid 4711\n@pid 42\n@src shell\n@home /home/al\n@cwd /root\n"}
	var early Result
	res, err := Probe(context.Background(), fe, Hint{}, ModeCWD, func(r Result) { early = r })
	if err != nil {
		t.Fatal(err)
	}
	if !res.Root || res.RPID != 4711 || res.PID != 42 || !early.Root || early.RPID != 4711 {
		t.Errorf("res = %+v, early = %+v", res, early)
	}
}
