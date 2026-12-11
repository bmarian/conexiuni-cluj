package router

import (
	"math"
	"slices"
	"strings"
)

type Business struct {
	Name     string
	Lat, Lon float64
}

// One OSM already has close by only lends it its name.
func withBusinesses(raw []pbfPlace, businesses []Business, box BBox) []pbfPlace {
	named, addresses := placeGrid{}, placeGrid{}
	osmNamed, businessNamed := map[string][]int{}, map[string]int{}
	for i, r := range raw {
		if r.kind == placeNamed || r.kind == placeAddress && r.name != "" {
			named.add(i, r.lat, r.lon)
			key := nameKey(r.name)
			osmNamed[key] = append(osmNamed[key], i)
		}
		if r.kind == placeAddress {
			addresses.add(i, r.lat, r.lon)
		}
	}
	for _, b := range businesses {
		if box.contains(b.Lat, b.Lon) {
			businessNamed[nameKey(b.Name)]++
		}
	}
	for _, b := range businesses {
		if !box.contains(b.Lat, b.Lon) {
			continue
		}
		own := words(b.Name)
		if len(own) == 0 {
			continue
		}
		if i := named.nearest(raw, b.Lat, b.Lon, func(r *pbfPlace) bool { return sameName(words(r.name), own) }); i >= 0 {
			raw[i].aliases += " " + b.Name
			continue
		}
		// Business pins can be far off.
		if key := nameKey(b.Name); len(osmNamed[key]) == 1 && businessNamed[key] == 1 {
			continue
		}
		var street string
		if i := addresses.nearest(raw, b.Lat, b.Lon, func(*pbfPlace) bool { return true }); i >= 0 {
			street = raw[i].street
		}
		tags := placeTags{kind: placeNamed, name: strings.TrimSpace(b.Name), street: street}
		raw = append(raw, pbfPlace{placeTags: tags, lat: b.Lat, lon: b.Lon, placed: true, business: true})
	}
	return raw
}

func nameKey(name string) string { return strings.Join(words(name), " ") }

func sameName(a, b []string) bool {
	if len(a) > len(b) {
		a, b = b, a
	}
	return len(a) > 0 && !slices.ContainsFunc(a, func(w string) bool {
		return !slices.ContainsFunc(b, func(o string) bool { return strings.HasPrefix(o, w) })
	})
}

type placeGrid map[[2]int32][]int

func (g placeGrid) add(i int, lat, lon float64) {
	c := cellOf(lat, lon)
	g[c] = append(g[c], i)
}

// Within nearbyReach, or -1.
func (g placeGrid) nearest(raw []pbfPlace, lat, lon float64, wanted func(*pbfPlace) bool) int {
	center := cellOf(lat, lon)
	cellMeters := gridCellDeg * metersPerDegree * math.Cos(lat*math.Pi/180)
	reach := int32(math.Ceil(nearbyReach / cellMeters))
	best, bestM := -1, nearbyReach
	for i := center[0] - reach; i <= center[0]+reach; i++ {
		for j := center[1] - reach; j <= center[1]+reach; j++ {
			for _, k := range g[[2]int32{i, j}] {
				if m := haversine(lat, lon, raw[k].lat, raw[k].lon); m < bestM && wanted(&raw[k]) {
					best, bestM = k, m
				}
			}
		}
	}
	return best
}
