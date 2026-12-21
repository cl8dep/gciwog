// Package storetest is the conformance suite every artifacts.Store engine must pass.
package storetest

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"strings"
	"testing"

	"gciwog/internal/artifacts"
)

type failing struct {
	n   int
	err error
}

func (f *failing) Read(p []byte) (int, error) {
	if f.n <= 0 {
		return 0, f.err
	}
	n := min(len(p), f.n)
	clear(p[:n])
	f.n -= n
	return n, nil
}

// Run checks a store from newStore, which must return an empty store on every call.
func Run(t *testing.T, newStore func(t *testing.T) artifacts.Store) {
	ctx := context.Background()
	read := func(t *testing.T, st artifacts.Store, job int64, typ string) ([]byte, int64) {
		t.Helper()
		r, size, err := st.Open(ctx, job, typ)
		if err != nil {
			t.Fatalf("Open(%d, %s): %v", job, typ, err)
		}
		defer r.Close()
		b, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		return b, size
	}

	t.Run("put open replace", func(t *testing.T) {
		st := newStore(t)
		if _, _, err := st.Open(ctx, 7, "archive"); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("Open missing = %v, want fs.ErrNotExist", err)
		}
		if n, err := st.Put(ctx, 7, "archive", strings.NewReader("hello")); err != nil || n != 5 {
			t.Fatalf("Put = %d, %v", n, err)
		}
		if _, err := st.Put(ctx, 7, "archive", strings.NewReader("hello world")); err != nil {
			t.Fatal(err)
		}
		if b, size := read(t, st, 7, "archive"); string(b) != "hello world" || size != 11 {
			t.Errorf("Open = %q, %d", b, size)
		}
	})

	t.Run("range and seek", func(t *testing.T) {
		st := newStore(t)
		st.Put(ctx, 1, "archive", strings.NewReader("0123456789"))
		r, _, err := st.Open(ctx, 1, "archive")
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		rs, ok := r.(io.ReadSeeker)
		if !ok {
			t.Skip("engine serves no ranges")
		}
		rs.Seek(3, io.SeekStart)
		buf := make([]byte, 4)
		if _, err := io.ReadFull(rs, buf); err != nil || string(buf) != "3456" {
			t.Errorf("range = %q, %v", buf, err)
		}
		if end, _ := rs.Seek(-2, io.SeekEnd); end != 8 {
			t.Errorf("SeekEnd = %d", end)
		}
		if b, _ := io.ReadAll(rs); string(b) != "89" {
			t.Errorf("tail = %q", b)
		}
	})

	t.Run("delete", func(t *testing.T) {
		st := newStore(t)
		st.Put(ctx, 2, "archive", strings.NewReader("a"))
		st.Put(ctx, 2, "junit", strings.NewReader("b"))
		st.Put(ctx, 3, "archive", strings.NewReader("c"))
		if err := st.Delete(2, "junit"); err != nil {
			t.Fatal(err)
		}
		if err := st.Delete(2, "junit"); err != nil {
			t.Errorf("Delete twice = %v", err)
		}
		if _, _, err := st.Open(ctx, 2, "junit"); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("deleted object opens: %v", err)
		}
		if err := st.DeleteJob(2); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.Open(ctx, 2, "archive"); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("DeleteJob left an object: %v", err)
		}
		if b, _ := read(t, st, 3, "archive"); string(b) != "c" {
			t.Error("DeleteJob touched another job")
		}
	})

	t.Run("type validation", func(t *testing.T) {
		st := newStore(t)
		for _, bad := range []string{"../x", "a/b", "", "/etc/passwd", ".", ".."} {
			if _, err := st.Put(ctx, 7, bad, strings.NewReader("x")); err == nil {
				t.Errorf("Put accepted %q", bad)
			}
			if _, _, err := st.Open(ctx, 7, bad); err == nil || errors.Is(err, fs.ErrNotExist) {
				t.Errorf("Open(%q) = %v, want a type error", bad, err)
			}
			if err := st.Delete(7, bad); err == nil {
				t.Errorf("Delete accepted %q", bad)
			}
		}
	})

	t.Run("failed put keeps the old object", func(t *testing.T) {
		st := newStore(t)
		boom := errors.New("boom")
		st.Put(ctx, 4, "archive", strings.NewReader("old"))
		if _, err := st.Put(ctx, 4, "archive", &failing{n: 100, err: boom}); err == nil {
			t.Fatal("Put should fail when the reader fails")
		}
		if b, _ := read(t, st, 4, "archive"); !bytes.Equal(b, []byte("old")) {
			t.Errorf("failed Put replaced the object with %d bytes", len(b))
		}
		if _, err := st.Put(ctx, 4, "new", &failing{n: 100, err: boom}); err == nil {
			t.Fatal("Put should fail when the reader fails")
		}
		if _, _, err := st.Open(ctx, 4, "new"); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("failed Put left an object: %v", err)
		}
	})
}
