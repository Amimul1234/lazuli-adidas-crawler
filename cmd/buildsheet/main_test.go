package main

import (
	"math"
	"testing"
)

func sec(name string, avg float64) secondary {
	return secondary{Name: name, AverageRating: avg, ValueRange: 5}
}

// Expected values are what the live product pages showed on 22 Dec 2026.
func TestPageRatingsMatchesLivePages(t *testing.T) {
	// JW0109: ja 5.0 (4 reviews), en 4.8 (21) -> page "商品レビュー＆評価 (25)", "評価： 4.9"
	ja := &ratingSummary{OverallRating: 5, ReviewCount: 4,
		SecondaryRatings: []secondary{sec("Fit", 2.75), sec("Length", 3.25), sec("Comfort", 4), sec("Quality", 4.5)}}
	en := &ratingSummary{OverallRating: 4.8, ReviewCount: 21,
		SecondaryRatings: []secondary{sec("Fit", 2.9047619), sec("Length", 2.8571429), sec("Comfort", 4.4761905), sec("Quality", 4.8571429)}}
	overall, count, aspects := pageRatings(ja, en)
	if count != 25 || math.Abs(overall-4.9) > 1e-9 {
		t.Errorf("JW0109: got %v (%d), want 4.9 (25)", overall, count)
	}
	if len(aspects) != 4 || aspects[0].Name != "Fit" || math.Abs(aspects[0].AverageRating-(2.75+2.9047619)/2) > 1e-9 {
		t.Errorf("JW0109 aspects: %+v", aspects)
	}

	// KE1379: no Japanese reviews, en 4.8 (143) -> page "(143)", "評価： 4.8", no aspect bars
	ja = &ratingSummary{}
	en = &ratingSummary{OverallRating: 4.8, ReviewCount: 143, SecondaryRatings: []secondary{sec("Fit", 3)}}
	overall, count, aspects = pageRatings(ja, en)
	if count != 143 || overall != 4.8 || len(aspects) != 0 {
		t.Errorf("KE1379: got %v (%d) aspects %d, want 4.8 (143) and none", overall, count, len(aspects))
	}

	// en feed missing: the page shows the Japanese summary alone
	overall, count, _ = pageRatings(&ratingSummary{OverallRating: 4, ReviewCount: 2}, nil)
	if overall != 4 || count != 2 {
		t.Errorf("ja only: got %v (%d)", overall, count)
	}
}

func TestCm(t *testing.T) {
	if v := cm("98cm"); v != 98.0 {
		t.Errorf("cm(98cm) = %v", v)
	}
	if v := cm("77 - 80cm"); v != nil {
		t.Errorf("ranges must stay text, got %v", v)
	}
}

func TestTechBullet(t *testing.T) {
	for _, s := range []string{"クライマクールテクノロジー", "FORMOTIONテクノロジー", "AEROREADY", "HEAT.RDY", "クライマウォーム断熱材"} {
		if !techBullet.MatchString(s) {
			t.Errorf("%q should match", s)
		}
	}
	for _, s := range []string{"スリムフィット", "ポリエステル100%", "スリーストライプス", "インターロック生地"} {
		if techBullet.MatchString(s) {
			t.Errorf("%q should not match", s)
		}
	}
}
