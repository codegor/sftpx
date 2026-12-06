package xfer

import (
	"context"
	"io"
	"testing"

	"sftpx/internal/transport"
)

// recordRemote answers a Check request with fixed records on stderr, the way CheckScript does.
type recordRemote struct {
	out []byte
}

func (r recordRemote) Run(_ context.Context, _ string, stdin io.Reader, _ io.Writer, stderr io.Writer) error {
	io.Copy(io.Discard, stdin)
	_, err := stderr.Write(r.out)
	return err
}

func (recordRemote) Describe() string {
	return "srv:/x"
}

func (recordRemote) Path() string {
	return "/x"
}

func (recordRemote) SSHPath() string {
	return "srv"
}

func checkRecord(kind string, fields ...string) []byte {
	return transport.EncodeRecord(transport.Record{Kind: kind, Fields: fields})
}

func TestCheckParsesPresentAndAbsentPaths(t *testing.T) {
	var out []byte
	out = append(out, checkRecord("ST", "f", "5", "100", "a.txt")...)
	out = append(out, checkRecord("ST", "d", "0", "200", "dir with space")...)
	out = append(out, checkRecord("ABSENT", "gone.txt")...)
	out = append(out, checkRecord("END", "3")...)
	res, err := Check(context.Background(), recordRemote{out: out}, []string{"a.txt", "dir with space", "gone.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Lost || res.RootMissing {
		t.Fatalf("lost = %v, rootMissing = %v", res.Lost, res.RootMissing)
	}
	if f := res.Files["a.txt"]; f.Kind != 'f' || f.Size != 5 || f.Mtime != 100 {
		t.Fatalf("a.txt = %+v", f)
	}
	if f := res.Files["dir with space"]; f.Kind != 'd' {
		t.Fatalf("folder = %+v", f)
	}
	if _, ok := res.Files["gone.txt"]; ok {
		t.Fatal("an absent path is listed as present")
	}
}

func TestCheckRootMissingMeansEveryPathAbsent(t *testing.T) {
	res, err := Check(context.Background(), recordRemote{out: checkRecord("ROOT", "/x")}, []string{"a.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.RootMissing || res.Lost || len(res.Files) != 0 {
		t.Fatalf("result = %+v", res)
	}
}

func TestCheckWithoutEndIsLost(t *testing.T) {
	out := checkRecord("ST", "f", "5", "100", "a.txt")
	res, err := Check(context.Background(), recordRemote{out: out}, []string{"a.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Lost {
		t.Fatal("a check without END is not lost")
	}
}
