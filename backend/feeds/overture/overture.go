package overture

import (
	"compress/gzip"
	"encoding/binary"
	"encoding/csv"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/parquet-go/parquet-go"

	"conexiuni-cluj/feeds"
	"conexiuni-cluj/router"
)

const (
	bucket = "https://overturemaps-us-west-2.s3.amazonaws.com"
	places = "/theme=places/type=place/"
	// Below it OSM confirms no more places than it does at the lowest confidence (design/overture-places.md).
	minConfidence = 0.6
	readChunk     = 4 << 20
	rowsPerRead   = 1024
	progressEvery = 10 * time.Second
	country       = "RO"
)

var romania = router.BBox{MinLat: 43.6, MinLon: 20.2, MaxLat: 48.3, MaxLon: 29.8}

// Not places people travel to by name.
var skipped = map[string]bool{"package_locker": true, "holiday_rental_home": true}

func Path() string { return filepath.Join("services", "overture", "romania-places.csv.gz") }

type row struct {
	Names struct {
		Primary string `parquet:"primary,optional"`
	} `parquet:"names,optional"`
	Confidence float64 `parquet:"confidence,optional"`
	BBox       struct {
		Xmin float64 `parquet:"xmin"`
		Ymin float64 `parquet:"ymin"`
	} `parquet:"bbox"`
	Taxonomy struct {
		Primary string `parquet:"primary,optional"`
	} `parquet:"taxonomy,optional"`
	BasicCategory   string `parquet:"basic_category,optional"`
	OperatingStatus string `parquet:"operating_status,optional"`
	Addresses       []struct {
		Country string `parquet:"country,optional"`
	} `parquet:"addresses,optional,list"`
}

func (r *row) kept() bool {
	category := r.Taxonomy.Primary
	if category == "" {
		category = r.BasicCategory
	}
	return strings.TrimSpace(r.Names.Primary) != "" && r.Confidence >= minConfidence && !skipped[category] &&
		(r.OperatingStatus == "" || r.OperatingStatus == "open") &&
		len(r.Addresses) > 0 && r.Addresses[0].Country == country
}

func Fetch(path string) error {
	release, err := newestRelease()
	if err != nil {
		return err
	}
	files, err := list(release + places)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return fmt.Errorf("overture: no places in %s", release)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	log.Printf("overture: reading %d files of %s", len(files), release)
	var kept, read atomic.Int64
	ticker := time.NewTicker(progressEvery)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-ticker.C:
				log.Printf("overture: %d businesses so far, %d of %d files read", kept.Load(), read.Load(), len(files))
			case <-done:
				return
			}
		}
	}()
	found := make([][][]string, len(files))
	failed := make([]error, len(files))
	var wg sync.WaitGroup
	for i, f := range files {
		wg.Go(func() {
			if found[i], failed[i] = businessesIn(f, &kept); failed[i] != nil {
				failed[i] = fmt.Errorf("overture: %s: %w", f.Key, failed[i])
			}
			read.Add(1)
		})
	}
	wg.Wait()
	ticker.Stop()
	close(done)
	if err := errors.Join(failed...); err != nil {
		return err
	}
	tmp := path + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	zw := gzip.NewWriter(out)
	w := csv.NewWriter(zw)
	for _, rows := range found {
		if err := w.WriteAll(rows); err != nil {
			out.Close()
			return err
		}
	}
	if err := errors.Join(w.Error(), zw.Close(), out.Close()); err != nil {
		return err
	}
	log.Printf("overture: %d businesses written to %s", kept.Load(), path)
	return os.Rename(tmp, path)
}

// No file reads as no businesses.
func Read(path string) ([]router.Business, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	rows, err := csv.NewReader(zr).ReadAll()
	if err != nil {
		return nil, err
	}
	out := make([]router.Business, 0, len(rows))
	for _, r := range rows {
		lat, errLat := strconv.ParseFloat(r[1], 64)
		lon, errLon := strconv.ParseFloat(r[2], 64)
		if err := errors.Join(errLat, errLon); err != nil {
			return nil, err
		}
		out = append(out, router.Business{Name: r[0], Lat: lat, Lon: lon})
	}
	return out, nil
}

func businessesIn(o object, kept *atomic.Int64) ([][]string, error) {
	f, err := parquet.OpenFile(remote{bucket + "/" + o.Key}, o.Size,
		parquet.SkipPageIndex(true), parquet.SkipBloomFilters(true), parquet.OptimisticRead(true), parquet.ReadBufferSize(readChunk))
	if err != nil {
		return nil, err
	}
	box := f.Root().Column("bbox")
	lonAt, latAt := box.Column("xmin").Index(), box.Column("ymin").Index()
	var out [][]string
	for i, group := range f.RowGroups() {
		chunks := f.Metadata().RowGroups[i].Columns
		if !overlaps(chunks[lonAt].MetaData.Statistics.MinValue, chunks[lonAt].MetaData.Statistics.MaxValue, romania.MinLon, romania.MaxLon) ||
			!overlaps(chunks[latAt].MetaData.Statistics.MinValue, chunks[latAt].MetaData.Statistics.MaxValue, romania.MinLat, romania.MaxLat) {
			continue
		}
		before := len(out)
		if out, err = appendGroup(out, group); err != nil {
			return nil, err
		}
		kept.Add(int64(len(out) - before))
	}
	return out, nil
}

func appendGroup(out [][]string, group parquet.RowGroup) ([][]string, error) {
	r := parquet.NewGenericRowGroupReader[row](group)
	defer r.Close()
	rows := make([]row, rowsPerRead)
	for {
		n, err := r.Read(rows)
		for _, b := range rows[:n] {
			lat, lon := b.BBox.Ymin, b.BBox.Xmin
			if !b.kept() || lat < romania.MinLat || lat > romania.MaxLat || lon < romania.MinLon || lon > romania.MaxLon {
				continue
			}
			out = append(out, []string{strings.TrimSpace(b.Names.Primary), formatDegrees(lat), formatDegrees(lon)})
		}
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

// Overture rounds positions to float32.
func formatDegrees(v float64) string { return strconv.FormatFloat(v, 'f', -1, 32) }

func overlaps(minRaw, maxRaw []byte, lo, hi float64) bool {
	least, okMin := statistic(minRaw)
	most, okMax := statistic(maxRaw)
	return !okMin || !okMax || least <= hi && most >= lo
}

func statistic(raw []byte) (float64, bool) {
	switch len(raw) {
	case 4:
		return float64(math.Float32frombits(binary.LittleEndian.Uint32(raw))), true
	case 8:
		return math.Float64frombits(binary.LittleEndian.Uint64(raw)), true
	}
	return 0, false
}

type remote struct{ url string }

func (r remote) ReadAt(p []byte, off int64) (int, error) {
	data, err := feeds.DownloadPart(r.url, off, int64(len(p)))
	if err != nil {
		return 0, err
	}
	n := copy(p, data)
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

type object struct {
	Key  string `xml:"Key"`
	Size int64  `xml:"Size"`
}

type listing struct {
	Prefixes []string `xml:"CommonPrefixes>Prefix"`
	Contents []object `xml:"Contents"`
}

func newestRelease() (string, error) {
	data, err := feeds.Download(bucket + "/?list-type=2&delimiter=/&prefix=release/")
	if err != nil {
		return "", err
	}
	var l listing
	if err := xml.Unmarshal(data, &l); err != nil {
		return "", err
	}
	if len(l.Prefixes) == 0 {
		return "", errors.New("overture: no releases")
	}
	// Releases are named by date.
	return strings.TrimSuffix(slices.Max(l.Prefixes), "/"), nil
}

func list(prefix string) ([]object, error) {
	data, err := feeds.Download(bucket + "/?list-type=2&prefix=" + prefix)
	if err != nil {
		return nil, err
	}
	var l listing
	if err := xml.Unmarshal(data, &l); err != nil {
		return nil, err
	}
	return slices.DeleteFunc(l.Contents, func(o object) bool { return !strings.HasSuffix(o.Key, ".parquet") }), nil
}
