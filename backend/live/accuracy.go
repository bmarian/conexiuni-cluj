package live

import (
	"conexiuni-cluj/predictions"
	"math"
	"strconv"
	"sync"
	"time"
)

// Shown live ETAs, scored against when the bus actually reached the stop.

const (
	accuracyMaxShownMin = 30
	AccuracyBinSec      = 30
	// Misses beyond this land in the last bin.
	accuracyMaxErrSec = 15 * 60
)

var AccuracyHorizons = []struct {
	Label    string
	From, To int
}{
	{"1-2", 1, 2},
	{"3-5", 3, 5},
	{"6-10", 6, 10},
	{"11-20", 11, 20},
	{"21-30", 21, 30},
}

var etaKindNames = map[predictions.EtaKind]string{
	predictions.EtaOnTrip:   "on_trip",
	predictions.EtaStanding: "standing",
	predictions.EtaFeeder:   "feeder",
}

type accuracyKey struct {
	vehicle int
	trip    string
	stop    int
}

type shownTime struct {
	minutes int
	at      int64
	kind    predictions.EtaKind
}

type pendingArrival struct {
	shown []shownTime
	gen   int
}

// noteShownTimes keeps the first prediction behind each whole minute a screen could show.
func (eng *Engine) noteShownTimes(table *liveTable) {
	now := table.AsOf.Unix()
	eng.accuracy.Lock()
	defer eng.accuracy.Unlock()
	eng.accuracy.gen++
	gen := eng.accuracy.gen
	for _, rows := range table.rowsByTrip {
		for _, row := range rows {
			for _, e := range row.Entries {
				if !e.Live || e.VehicleID == 0 {
					continue
				}
				key := accuracyKey{vehicle: e.VehicleID, trip: row.TripID, stop: row.StopID}
				minutes := int(math.Round(float64(e.At-now) / 60))
				p := eng.accuracy.pending[key]
				if p == nil {
					if minutes < 1 || minutes > accuracyMaxShownMin {
						continue
					}
					p = &pendingArrival{}
					eng.accuracy.pending[key] = p
				}
				p.gen = gen
				if minutes >= 1 && minutes <= accuracyMaxShownMin && !p.has(minutes) {
					p.shown = append(p.shown, shownTime{minutes: minutes, at: e.At, kind: e.kind})
				}
			}
		}
	}
	// Two polls without the bus at that stop: it went past unseen, or the trip ended.
	for key, p := range eng.accuracy.pending {
		if gen-p.gen >= 2 {
			delete(eng.accuracy.pending, key)
		}
	}
}

func (p *pendingArrival) has(minutes int) bool {
	for _, s := range p.shown {
		if s.minutes == minutes {
			return true
		}
	}
	return false
}

func (eng *Engine) noteArrival(vehicleID int, routeID int, tripID string, stopID int, at time.Time) {
	key := accuracyKey{vehicle: vehicleID, trip: tripID, stop: stopID}
	eng.accuracy.Lock()
	p := eng.accuracy.pending[key]
	delete(eng.accuracy.pending, key)
	eng.accuracy.Unlock()
	if p == nil {
		return
	}
	route := strconv.Itoa(routeID)
	for _, s := range p.shown {
		errSec := at.Unix() - s.at
		eng.RecordEvent("eta_error", accuracyStatsKey(s, errSec))
		eng.recordLineMiss(route, errSec)
	}
}

const LineAccuracyMetric = "eta_line"

// Keys "route|n" shown times, "route|off" a minute or more out, "route|abs" seconds out, summed.
func (eng *Engine) recordLineMiss(route string, errSec int64) {
	eng.RecordEvent(LineAccuracyMetric, route+"|n")
	if bin := errorBin(errSec); bin < -60/AccuracyBinSec || bin >= 60/AccuracyBinSec {
		eng.RecordEvent(LineAccuracyMetric, route+"|off")
	}
	errSec = max(-accuracyMaxErrSec, min(accuracyMaxErrSec, errSec))
	eng.RecordCount(LineAccuracyMetric, route+"|abs", int(max(errSec, -errSec)))
}

// accuracyStatsKey is "kind|horizon|bin"; bin b holds misses in [30b, 30b+30) s, positive when the bus came later.
func accuracyStatsKey(s shownTime, errSec int64) string {
	horizon := ""
	for _, h := range AccuracyHorizons {
		if s.minutes >= h.From && s.minutes <= h.To {
			horizon = h.Label
		}
	}
	return etaKindNames[s.kind] + "|" + horizon + "|" + strconv.Itoa(errorBin(errSec))
}

func errorBin(errSec int64) int {
	errSec = max(-accuracyMaxErrSec, min(accuracyMaxErrSec, errSec))
	return int(math.Floor(float64(errSec) / AccuracyBinSec))
}

// Scored twice: against our timetable and against CTP's departure alone.
func (eng *Engine) noteTimetableArrival(tracker *tripSegmentTracker, pos int, departureMin float64, at time.Time, loc *time.Location) {
	arrivedMin, bucket := localMinutes(float64(at.Unix()), loc)
	dayType := eng.profileDay(at)
	departureBucket := int(departureMin) % 1440 / segmentBucketMinutes * segmentBucketMinutes
	learned, seed := eng.tripCumulativeOffsets(tracker, dayType, bucket), eng.tripSeedOffsets(tracker, dayType, departureBucket)
	if pos >= len(learned) || pos >= len(seed) {
		return
	}
	shown := learned[pos]
	if start := eng.offered.TimetableStart(tracker.TripID); pos > start && start+1 < len(learned) {
		delay, _ := eng.snapshotScheduleDelay(tracker.RouteID, tracker.DirectionID, dayType, bucket)
		shown += math.Max(delay, learned[start]-learned[start+1])
	}
	miss := func(offsetSec float64) string {
		return strconv.Itoa(errorBin(int64(math.Round(wrapDayMinutes(arrivedMin-departureMin-offsetSec/60) * 60))))
	}
	eng.RecordEvent("timetable_error", "ours|"+miss(shown))
	eng.RecordEvent("timetable_error", "ctp|"+miss(seed[pos]))
}

type accuracyState struct {
	sync.Mutex
	gen     int
	pending map[accuracyKey]*pendingArrival
}
