package overture

import (
	"encoding/binary"
	"math"
	"path/filepath"
	"testing"
)

func float64Bytes(v float64) []byte {
	return binary.LittleEndian.AppendUint64(nil, math.Float64bits(v))
}

func float32Bytes(v float32) []byte {
	return binary.LittleEndian.AppendUint32(nil, math.Float32bits(v))
}

func TestARowGroupIsReadOnlyWhenItMeetsRomania(t *testing.T) {
	if !overlaps(float64Bytes(23.1), float64Bytes(24.2), romania.MinLon, romania.MaxLon) {
		t.Fatal("Cluj's longitudes are in Romania")
	}
	if overlaps(float32Bytes(2.1), float32Bytes(9.8), romania.MinLon, romania.MaxLon) {
		t.Fatal("Western Europe is not")
	}
	if !overlaps(nil, nil, romania.MinLon, romania.MaxLon) {
		t.Fatal("a group without statistics is read")
	}
}

func TestOnlyOpenNamedConfidentBusinessesAreKept(t *testing.T) {
	var r row
	r.Names.Primary, r.Confidence = "Sunet Auto", 0.8
	r.Addresses = append(r.Addresses, struct {
		Country string `parquet:"country,optional"`
	}{Country: country})
	if !r.kept() {
		t.Fatal("a named open business in Romania is kept")
	}
	for name, change := range map[string]func(*row){
		"unsure":   func(r *row) { r.Confidence = minConfidence / 2 },
		"closed":   func(r *row) { r.OperatingStatus = "permanently_closed" },
		"locker":   func(r *row) { r.Taxonomy.Primary = "package_locker" },
		"nameless": func(r *row) { r.Names.Primary = " " },
		"abroad":   func(r *row) { r.Addresses[0].Country = "HU" },
	} {
		c := r
		c.Addresses = append(c.Addresses[:0:0], r.Addresses...)
		change(&c)
		if c.kept() {
			t.Errorf("%s is kept", name)
		}
	}
}

func TestNoFileIsNoBusinesses(t *testing.T) {
	got, err := Read(filepath.Join(t.TempDir(), "missing.csv.gz"))
	if err != nil || got != nil {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestAPartIsNamedByItsNumber(t *testing.T) {
	key := "release/2026-11-18.0/theme=places/type=place/part-00007-fa22485f-2128-52ce-bbc1-4c0106410c3c-c000.zstd.parquet"
	if got := partName(key); got != "part-00007" {
		t.Fatalf("got %q", got)
	}
}
