package router

import "testing"

var businessBox = BBox{46.70, 23.45, 46.84, 23.73}

func businessPlaces(businesses []Business) *Places {
	raw := []pbfPlace{
		{placeTags: placeTags{kind: placeTown, name: "Cluj-Napoca", big: true}, lat: 46.77, lon: 23.59, placed: true},
		{placeTags: placeTags{kind: placeNamed, name: "Hotel Carpați"}, lat: 46.7700, lon: 23.6000, placed: true},
		{placeTags: placeTags{kind: placeAddress, street: "Strada Fabricii", number: "2"}, lat: 46.7800, lon: 23.6500, placed: true},
	}
	return newPlaces(raw, businesses, businessBox)
}

func TestABusinessOSMHasOnlyAddsItsName(t *testing.T) {
	p := businessPlaces([]Business{{Name: "Hotel Carpați Cluj Centru", Lat: 46.7701, Lon: 23.6002}})
	if p.Count() != businessPlaces(nil).Count() {
		t.Fatalf("%d places", p.Count())
	}
	if got := labels(p.Search("carpati centru", 5)); len(got) != 1 || got[0] != "Hotel Carpați, Cluj-Napoca" {
		t.Fatalf("got %q", got)
	}
}

func TestABusinessTakesTheStreetOfTheNearestAddress(t *testing.T) {
	p := businessPlaces([]Business{{Name: "Sunet Auto", Lat: 46.7801, Lon: 23.6502}})
	if got := labels(p.Search("sunet auto", 1)); len(got) != 1 || got[0] != "Sunet Auto, Strada Fabricii, Cluj-Napoca" {
		t.Fatalf("got %q", got)
	}
}

func TestTheOnlyBusinessOfANameIsTheOSMPlaceOfThatName(t *testing.T) {
	p := businessPlaces([]Business{{Name: "Hotel Carpați", Lat: 46.7900, Lon: 23.6000}})
	if got := p.Search("hotel carpati", 5); len(got) != 1 || got[0].Lat != 46.77 {
		t.Fatalf("got %+v", got)
	}
}

func TestBranchesStayAfterTheOSMPlaceOfTheirName(t *testing.T) {
	p := businessPlaces([]Business{{Name: "Hotel Carpați", Lat: 46.7700, Lon: 23.5900}, {Name: "Hotel Carpați", Lat: 46.7300, Lon: 23.5500}})
	got := p.Search("hotel carpati", 5)
	if len(got) != 3 || got[0].Lat != 46.77 {
		t.Fatalf("got %+v", got)
	}
}

func TestABusinessOutsideTheCityIsLeftOut(t *testing.T) {
	p := businessPlaces([]Business{{Name: "Sunet Auto", Lat: 45.75, Lon: 21.23}})
	if got := p.Search("sunet auto", 1); len(got) != 0 {
		t.Fatalf("got %+v", got)
	}
}
