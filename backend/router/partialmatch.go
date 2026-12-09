package router

import (
	"math"
	"slices"
	"strings"
)

// Places whose whole name is in the query, with no word left over rarer than the name's rarest.
func (p *Places) partial(tokens []string) []placeHit {
	seen := make(map[int32]bool)
	var hits []placeHit
	for _, t := range tokens {
		r := []rune(t)
		for _, id := range p.index[string(r[:min(3, len(r))])] {
			if seen[id] {
				continue
			}
			seen[id] = true
			e := &p.entries[id]
			if score, ok := p.partialMatch(e, tokens); ok {
				hits = append(hits, placeHit{id: id, score: score, dist: haversine(e.lat, e.lon, p.center.Lat, p.center.Lon)})
			}
		}
	}
	return hits
}

func (p *Places) partialMatch(e *placeEntry, tokens []string) (float64, bool) {
	return p.wholeNameIn(e.words[:e.own], e.words, tokens)
}

func (p *Places) Answers(name, query string) bool {
	own := words(name)
	_, ok := p.wholeNameIn(own, own, queryWords(query))
	return ok
}

func (p *Places) wholeNameIn(own, all, tokens []string) (float64, bool) {
	rarest := math.Inf(-1)
	for _, w := range own {
		if p.generic(w) {
			continue
		}
		if !slices.Contains(tokens, w) {
			return 0, false
		}
		rarest = max(rarest, p.surprise(w))
	}
	if math.IsInf(rarest, -1) {
		return 0, false
	}
	score := 0.0
	for _, t := range tokens {
		if slices.ContainsFunc(all, func(w string) bool { return strings.HasPrefix(w, t) }) {
			score++
		} else if p.surprise(t) > rarest {
			return 0, false
		}
	}
	return score, true
}

// How rare a word is among the city's places.
func (p *Places) surprise(word string) float64 {
	return math.Log(float64(len(p.entries)+1) / float64(p.wordCounts[word]+1))
}
