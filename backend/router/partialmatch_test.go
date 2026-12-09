package router

import "testing"

func partialPlaces() *Places {
	named := func(name string, lat float64) pbfPlace {
		return pbfPlace{placeTags: placeTags{kind: placeNamed, name: name}, lat: lat, lon: 23.60, placed: true}
	}
	raw := []pbfPlace{
		{placeTags: placeTags{kind: placeTown, name: "Cluj-Napoca", big: true}, lat: 46.77, lon: 23.59, placed: true},
		named("Attitude Dance", 46.771),
		named("Studio Unu", 46.772),
		named("Studio Doi", 46.773),
		named("Foto Studio", 46.774),
		named("Precision", 46.775),
	}
	return newPlaces(raw, nil, BBox{46.70, 23.45, 46.84, 23.73})
}

func TestACommonWordMoreThanTheNameStillFindsIt(t *testing.T) {
	if got := labels(partialPlaces().Search("attitude dance studio", 5)); len(got) != 1 || got[0] != "Attitude Dance, Cluj-Napoca" {
		t.Fatalf("got %q", got)
	}
}

func TestARareWordMoreThanTheNameFindsNothing(t *testing.T) {
	if got := partialPlaces().Search("acoustic precision", 5); len(got) != 0 {
		t.Fatalf("got %+v", got)
	}
}

func TestEveryWordOfTheNameMustBeInTheQuery(t *testing.T) {
	if got := partialPlaces().Search("attitude studio", 5); len(got) != 0 {
		t.Fatalf("got %+v", got)
	}
}

func TestAPlaceAnswersAQueryOfItsNameAndCommonWords(t *testing.T) {
	p := partialPlaces()
	if !p.Answers("Attitude Dance", "attitude dance studio") {
		t.Fatal("studio is a common word")
	}
	if p.Answers("Precision", "acoustic precision") {
		t.Fatal("acoustic is rarer than the name")
	}
}
