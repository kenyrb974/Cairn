package transfer_test

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/adapters/pterodactyl"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/transfer"
)

// TestHugeServer copies CAIRN_TEST_HUGE_GB gigabytes that nothing can
// compress, from a node to another that are made up: the files are drawn as
// they are read, and only their sums are kept. The first one hangs up twice in
// the middle, the second one once. It tells the memory and the time Cairn
// needs, not what a real node does: see TestOnARealPanel.
func TestHugeServer(t *testing.T) {
	gb, _ := strconv.Atoi(os.Getenv("CAIRN_TEST_HUGE_GB"))
	if gb == 0 {
		t.Skip("CAIRN_TEST_HUGE_GB is not set")
	}
	const fileSize = 256 << 20
	files, small := gb*4, 200_000 // and as many files as a big server has
	sent := map[string]string{}
	got := map[string]string{}
	var opened, uploads atomic.Int32
	total := int64(files) * fileSize

	// A stream that is the same each time.
	fill := func(w io.Writer) error {
		gz, _ := gzip.NewWriterLevel(w, gzip.NoCompression)
		tw := tar.NewWriter(gz)
		sums := map[string]string{}
		put := func(name string, seed, size int) error {
			var key [32]byte
			binary.LittleEndian.PutUint64(key[:], uint64(seed))
			if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(size)}); err != nil {
				return err
			}
			sum := sha256.New()
			_, err := io.Copy(io.MultiWriter(tw, sum), io.LimitReader(rand.NewChaCha8(key), int64(size)))
			sums[name] = string(sum.Sum(nil))
			return err
		}
		for i := range small {
			if err := put(fmt.Sprintf("world/region/%d/%d.mca", i/1000, i), i, i%5000); err != nil {
				return err
			}
		}
		for i := range files {
			if err := put(fmt.Sprintf("world/%d.dat", i), small+i, fileSize); err != nil {
				return err
			}
		}
		if err := tw.Close(); err != nil {
			return err
		}
		if err := gz.Close(); err != nil {
			return err
		}
		maps.Copy(sent, sums)
		return nil
	}
	count := &counting{w: io.Discard}
	if err := fill(count); err != nil {
		t.Fatal(err)
	}
	length := count.n

	mux := http.NewServeMux()
	var srv *httptest.Server
	mux.HandleFunc("GET /api/client/servers/{s}/backups/{b}/download", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"attributes":{"url":"%s/node/backup"}}`, srv.URL)
	})
	mux.HandleFunc("GET /node/backup", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
		end := length
		switch opened.Add(1) { // the first is the reading, the second the copy
		case 2:
			end = length * 2 / 5
		case 3:
			end = length * 3 / 5
		}
		if err := fill(&counting{w: w, end: end}); err != nil {
			panic(http.ErrAbortHandler)
		}
	})
	mux.HandleFunc("GET /api/client/servers/{s}/files/upload", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"attributes":{"url":"%s/node/upload?token=x"}}`, srv.URL)
	})
	mux.HandleFunc("POST /node/upload", func(_ http.ResponseWriter, r *http.Request) {
		mr, err := r.MultipartReader()
		if err != nil {
			panic(err)
		}
		part, err := mr.NextPart()
		if err != nil {
			panic(err)
		}
		if uploads.Add(1) == 5 {
			_, _ = io.CopyN(io.Discard, part, 50<<20)
			panic(http.ErrAbortHandler)
		}
		gz, err := gzip.NewReader(part)
		if err != nil {
			panic(err)
		}
		for tr := tar.NewReader(gz); ; {
			h, err := tr.Next()
			if err == io.EOF {
				return
			}
			sum := sha256.New()
			if err == nil {
				_, err = io.Copy(sum, tr)
			}
			if err != nil {
				panic(err)
			}
			got[h.Name] = string(sum.Sum(nil))
		}
	})
	mux.HandleFunc("POST /api/client/servers/{s}/files/{what}", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	srv = httptest.NewServer(mux)
	defer srv.Close()

	a, err := pterodactyl.New("eu", "pterodactyl", srv.URL, "ptla_x", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.AllowPower("ptlc_x", ""); err != nil {
		t.Fatal(err)
	}
	place, err := a.Place(t.Context(), core.Server{UUID: "u"})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	want, err := transfer.Read(t.Context(), place, "b", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("read %s in %v, %s", transfer.Size(want.Bytes()), time.Since(start).Round(time.Second), peak())
	start = time.Now()
	did, err := transfer.Copy(t.Context(), place, "b", place, want, nil, nil, 0, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("copy %+v in %v, %s", did, time.Since(start).Round(time.Second), peak())
	if len(got) != files+small || !maps.Equal(got, sent) || did.Bytes < total {
		t.Errorf("%d files of %d arrived as they were", len(got), len(sent))
	}
	if opened.Load() != 4 || int(uploads.Load()) < gb {
		t.Errorf("%d downloads, %d uploads: nothing was cut", opened.Load(), uploads.Load())
	}
}

type counting struct {
	w      io.Writer
	n, end int64 // end: where the connection falls
}

func (c *counting) Write(b []byte) (int, error) {
	if c.end > 0 && c.n+int64(len(b)) > c.end {
		return 0, io.ErrClosedPipe
	}
	n, err := c.w.Write(b)
	c.n += int64(n)
	return n, err
}

// peak is the most memory this program ever had, both nodes included.
func peak() string {
	raw, _ := os.ReadFile("/proc/self/status")
	_, after, _ := strings.Cut(string(raw), "VmHWM:")
	line, _, _ := strings.Cut(after, "\n")
	return "at most " + strings.TrimSpace(line)
}
