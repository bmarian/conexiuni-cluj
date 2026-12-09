package planner

import (
	"conexiuni-cluj/feeds"
	"conexiuni-cluj/feeds/overture"
	"conexiuni-cluj/geo"
	"conexiuni-cluj/models"
	"conexiuni-cluj/router"
	"conexiuni-cluj/transit"
	"conexiuni-cluj/web"
	"errors"
	"fmt"
	"hash/fnv"
	"math"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

const (
	// Must match the clients' walking pace.
	plannerWalkSpeed   = 80.0 / 60
	plannerMaxWalk     = 15 * time.Minute
	plannerMaxTransfer = 30 * time.Minute
	plannerTicketCost  = 15 * time.Minute
)

func OSMPath() string { return filepath.Join("services", "osm", "romania-latest.osm.pbf") }

// Locate names the town and street at each point, from the OSM extract.
func Locate(points []feeds.Point) ([]string, []string, error) {
	f, err := os.Open(OSMPath())
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	at := make([]router.Point, len(points))
	for i, p := range points {
		at[i] = router.Point{Lat: p.Lat, Lon: p.Lon}
	}
	towns, streets, err := router.Localities(f, at)
	debug.FreeOSMemory()
	return towns, streets, err
}

// nil until the walk graph is read.
func (s *Service) Places() *router.Places { return s.places.Load() }

// Nil until first read.
func (s *Service) Streets() *router.Streets { return s.reached.Load() }

// plannerNetwork is the timetable around at's service day, rebuilt when the learned offsets roll over.
func (s *Service) plannerNetwork(at time.Time) (*router.Network, error) {
	s.mu.Lock()
	if s.streets == nil {
		if err := s.readPlannerStreets(); err != nil {
			s.mu.Unlock()
			return nil, err
		}
	}

	day := time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, at.Location())
	key := day.Format("2006-01-02")
	if period := s.timing.Period(); period != s.period || s.networks == nil {
		s.period, s.networks = period, make(map[string]*router.Network)
	}
	if n, ok := s.networks[key]; ok {
		s.mu.Unlock()
		return n, nil
	}
	streets := s.streets
	if !livePlanDay(key, time.Now().In(at.Location()), s.timing.Horizon()) {
		// Built outside the lock: one far-off date must not hold up everyone's plans.
		s.mu.Unlock()
		return s.buildPlannerNetwork(streets, day)
	}
	defer s.mu.Unlock()
	n, err := s.buildPlannerNetwork(streets, day)
	if err != nil {
		return nil, err
	}
	s.networks[key] = n
	return n, nil
}

// readPlannerStreets reads the walk graph again when the served stops changed. The caller holds the lock.
func (s *Service) readPlannerStreets() error {
	stops, err := s.servedStops()
	if err != nil {
		return err
	}
	h := fnv.New64a()
	for _, s := range stops {
		fmt.Fprint(h, s.StopID, s.StopLat, s.StopLon)
	}
	stopsKey := h.Sum64()
	if s.streets != nil && s.stopsKey == stopsKey {
		return nil
	}
	streets, places, err := s.buildPlannerStreets(stops)
	if err != nil {
		return err
	}
	s.streets, s.stopsKey, s.networks = streets, stopsKey, nil
	s.places.Store(places)
	s.reached.Store(streets)
	return nil
}

func (s *Service) buildPlannerNetwork(streets *router.Streets, day time.Time) (*router.Network, error) {
	started := time.Now()
	patterns, err := s.plannerPatterns(day)
	if err != nil {
		return nil, err
	}
	n := streets.Network(patterns)
	runs := 0
	for _, p := range patterns {
		runs += len(p.Trips)
	}
	s.store.Logf("planner: %d patterns, %d runs around %s in %s", len(patterns), runs, day.Format("2006-01-02"), time.Since(started).Round(time.Millisecond))
	return n, nil
}

// Only the days clients keep re-planning on live data stay built; any other date is one request.
func livePlanDay(key string, now time.Time, horizon time.Duration) bool {
	return key == now.Format("2006-01-02") || key == now.Add(horizon).Format("2006-01-02")
}

// servedStops are the stops some trip calls at; Tranzy also lists stops of other cities.
func (s *Service) servedStops() ([]models.Stop, error) {
	stops, err := s.data.Stops(transit.StopFilter{})
	if err != nil {
		return nil, err
	}
	calls, err := s.data.TripStops()
	if err != nil {
		return nil, err
	}
	served := make(map[int]bool, len(stops))
	for _, c := range calls {
		served[c.StopID] = true
	}
	out := make([]models.Stop, 0, len(served))
	for _, stop := range stops {
		if served[stop.StopID] && !s.data.StopHidden(stop.StopID) {
			out = append(out, stop)
		}
	}
	if len(out) == 0 {
		return nil, plannerUnavailableError{fmt.Errorf("planner: no served stops yet")}
	}
	slices.SortFunc(out, func(a, b models.Stop) int { return a.StopID - b.StopID })
	return out, nil
}

func (s *Service) buildPlannerStreets(stops []models.Stop) (*router.Streets, *router.Places, error) {
	return s.buildStreets(stops, router.Options{
		WalkSpeed:     plannerWalkSpeed,
		MaxWalk:       plannerMaxWalk,
		MaxTransfer:   plannerMaxTransfer,
		TransferSlack: s.timing.TransferSlack(),
		TicketCost:    plannerTicketCost,
	})
}

func (s *Service) buildStreets(stops []models.Stop, opt router.Options) (*router.Streets, *router.Places, error) {
	started := time.Now()
	box := router.BBox{MinLat: math.Inf(1), MinLon: math.Inf(1), MaxLat: math.Inf(-1), MaxLon: math.Inf(-1)}
	routerStops := make([]router.Stop, len(stops))
	for i, s := range stops {
		routerStops[i] = router.Stop{ID: s.StopID, Lat: s.StopLat, Lon: s.StopLon}
		box.MinLat, box.MaxLat = math.Min(box.MinLat, s.StopLat), math.Max(box.MaxLat, s.StopLat)
		box.MinLon, box.MaxLon = math.Min(box.MinLon, s.StopLon), math.Max(box.MaxLon, s.StopLon)
	}
	businesses, err := overture.Read(overture.Path())
	if err != nil {
		return nil, nil, err
	}
	f, err := os.Open(OSMPath())
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	walk, places, err := router.Load(f, businesses, box.Grow(opt.WalkSpeed*max(opt.MaxWalk, opt.MaxTransfer).Seconds()))
	if err != nil {
		return nil, nil, err
	}
	streets := router.NewStreets(walk, routerStops, opt)
	// Reading the country extract peaks far above what the graph keeps.
	debug.FreeOSMemory()
	s.store.Logf("planner: walk graph of %d nodes for %d stops, %d places, in %s, transfer slack %s", walk.Nodes(), len(stops), places.Count(), time.Since(started).Round(time.Millisecond), opt.TransferSlack)
	return streets, places, nil
}

// Runs of the day before, the day and the day after, timed like the stop pages.
func (s *Service) plannerPatterns(day time.Time) ([]router.PatternInput, error) {
	routes, err := s.data.Routes(transit.RouteFilter{})
	if err != nil {
		return nil, err
	}
	var out []router.PatternInput
	for _, route := range routes {
		rsn := route.RouteShortName
		if s.data.LineHidden(rsn) {
			continue
		}
		base, routeID, err := s.data.BaseStopTimes(transit.StopTimeFilter{RouteShortName: &rsn})
		if err != nil || routeID == 0 {
			continue
		}
		timetable, _ := s.data.Timetable(rsn)
		if timetable == nil {
			continue
		}
		cumulative := make(map[string]map[string][]float64)
		offsetsAt := func(departure time.Time, tripID string) []float64 {
			key := s.timing.ProfileKey(departure)
			byTrip, ok := cumulative[key]
			if !ok {
				timed := s.timing.TimedStopTimes(base, routeID, departure)
				byTrip = make(map[string][]float64, 2)
				for _, suffix := range []string{models.OutgoingSuffix, models.IncomingSuffix} {
					id := strconv.Itoa(routeID) + suffix
					total := 0.0
					for _, st := range s.data.Passenger(transit.TripStopTimes(timed, id)) {
						total += st.OffsetArrivalTime
						byTrip[id] = append(byTrip[id], total)
					}
				}
				cumulative[key] = byTrip
			}
			return byTrip[tripID]
		}
		for dir, suffix := range []string{models.OutgoingSuffix, models.IncomingSuffix} {
			tripID := strconv.Itoa(routeID) + suffix
			rows := s.data.Passenger(transit.TripStopTimes(base, tripID))
			if len(rows) < 2 {
				continue
			}
			p := router.PatternInput{RouteID: routeID, Key: tripID, Stops: make([]int, len(rows)), OwnTicket: s.OwnTicket != nil && s.OwnTicket(rsn)}
			for i, st := range rows {
				p.Stops[i] = st.StopID
			}
			for shift := -1; shift <= 1; shift++ {
				date := day.AddDate(0, 0, shift)
				for _, m := range transit.Departures(timetable, s.timing.ScheduleDay(date), dir) {
					departure := time.Date(date.Year(), date.Month(), date.Day(), 0, int(m), 0, 0, date.Location())
					offsets := offsetsAt(departure, tripID)
					if len(offsets) != len(rows) {
						continue
					}
					run := make([]int64, len(rows))
					for i, o := range offsets {
						run[i] = departure.Unix() + int64(math.Round(o))
					}
					p.Trips = append(p.Trips, run)
				}
			}
			if len(p.Trips) > 0 {
				out = append(out, p)
			}
		}
	}
	return out, nil
}

type planStop struct {
	Name string  `json:"name"`
	Lat  float64 `json:"lat"`
	Lon  float64 `json:"lon"`
}

type planLine struct {
	ShortName string           `json:"short_name"`
	LongName  string           `json:"long_name"`
	Color     string           `json:"color"`
	Colorful  string           `json:"colorful"`
	Type      models.RouteType `json:"type"`
}

type planRide struct {
	RouteID   int    `json:"route_id"`
	TripID    string `json:"trip_id"`
	Depart    int64  `json:"depart"`
	Arrive    int64  `json:"arrive"`
	Live      bool   `json:"live,omitempty"`
	VehicleID int    `json:"vehicle_id,omitempty"`
}

// Unix seconds.
type planRun struct {
	Depart int64      `json:"depart"`
	Arrive int64      `json:"arrive"`
	Rides  []planRide `json:"rides"`
}

// Stops are 0 at the origin and the destination; Lines are the lines of the buses the runs take.
type planLeg struct {
	Kind    string  `json:"kind"`
	From    int     `json:"from"`
	To      int     `json:"to"`
	Passed  []int   `json:"passed,omitempty"`
	Meters  float64 `json:"meters,omitempty"`
	Seconds int64   `json:"seconds"`
	Path    string  `json:"path"`
	Lines   []int   `json:"lines,omitempty"`
}

type planOption struct {
	Key       string    `json:"key"`
	Transfers int       `json:"transfers"`
	WalkM     float64   `json:"walk_m"`
	Legs      []planLeg `json:"legs"`
	Runs      []planRun `json:"runs"`
}

// Seconds until the timings change; 0 when they don't.
type planResponse struct {
	Options   []planOption        `json:"options"`
	Stops     map[string]planStop `json:"stops"`
	Lines     map[string]planLine `json:"lines"`
	RefreshIn int64               `json:"refresh_in"`
	Beyond    *planBeyond         `json:"beyond,omitempty"`
}

// Runs after every ingest and every hidden stop, the only changes to served stops, so plans never re-read them.
// Warm reads the streets and builds today's network, so the first plan does not wait for them.
func (s *Service) Warm() {
	s.mu.Lock()
	err := s.readPlannerStreets()
	s.mu.Unlock()
	if err == nil {
		_, err = s.plannerNetwork(time.Now().In(s.loc))
	}
	if err != nil {
		s.store.Logf("planner: %v", err)
	}
}

func (s *Service) plan(c fiber.Ctx) error {
	fromLat, fromLng, toLat, toLng, err := parsePlanCoords(c)
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
	}
	when, arriveBy, err := parsePlanTime(c, s.loc)
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
	}
	if when.IsZero() {
		when = time.Now().In(s.loc)
	}
	release, ok := acquirePlanSlot(web.ClientHash(c))
	if !ok {
		return c.SendStatus(fiber.StatusServiceUnavailable)
	}
	defer release()
	asked := when
	last := c.Query("last") == "true"
	n, err := s.plannerNetwork(when)
	if err == nil && last {
		when, arriveBy = time.Unix(n.QuietEnd(when.Unix()), 0).In(s.loc), true
		n, err = s.plannerNetwork(when)
	}
	if err != nil {
		s.store.Logf("plan: %v", err)
		var starting plannerUnavailableError
		if errors.As(err, &starting) {
			c.Set("Retry-After", "10")
			return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"error": "planner still starting", "retry_after_seconds": 10})
		}
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "routing failed"})
	}

	from, to := router.Point{Lat: fromLat, Lon: fromLng}, router.Point{Lat: toLat, Lon: toLng}
	resp := planResponse{Options: []planOption{}, Stops: map[string]planStop{}, Lines: map[string]planLine{}}
	q := router.Query{From: from, To: to, Time: when, ArriveBy: arriveBy, Runs: runsShown, Last: last}
	wanted := q
	resp.Beyond = beyondReach(n, &q)
	if resp.Beyond != nil && q.From == q.To {
		s.notePlanMiss(c, n, wanted, nil, true)
		c.Set("Cache-Control", web.Revalidate)
		return c.JSON(resp)
	}
	var refresh func(firsts []int64) int64
	if !arriveBy {
		q.Live, refresh = s.timing.LiveAt(when)
	}
	options := n.Plan(q)
	if resp.Beyond != nil {
		// Walking to the nearest stop of a place no line reaches is no answer.
		options = slices.DeleteFunc(options, func(o router.Option) bool { return o.Rides == 0 })
	}
	s.notePlanMiss(c, n, wanted, options, resp.Beyond != nil)
	if last && len(options) == 1 && options[0].Rides == 0 {
		// No bus at all: the walk, from now.
		options[0].Runs[0] = router.Run{Depart: asked.Unix(), Arrive: asked.Unix() + options[0].Legs[0].Secs}
	}

	if err := s.describePlan(&resp, options); err != nil {
		s.store.Logf("plan: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "routing failed"})
	}

	if refresh != nil {
		var firsts []int64
		for _, o := range options {
			if o.Rides > 0 {
				firsts = append(firsts, o.Runs[0].Rides[0].Depart)
			}
		}
		resp.RefreshIn = refresh(firsts)
	}
	c.Set("Cache-Control", web.Revalidate)
	return c.JSON(resp)
}

func (s *Service) describePlan(resp *planResponse, options []router.Option) error {
	stops, err := s.data.Stops(transit.StopFilter{})
	if err != nil {
		return err
	}
	routes, err := s.data.Routes(transit.RouteFilter{})
	if err != nil {
		return err
	}
	stopByID := make(map[int]models.Stop, len(stops))
	for _, s := range stops {
		stopByID[s.StopID] = s
	}
	routeByID := make(map[int]models.Route, len(routes))
	for _, r := range routes {
		routeByID[r.RouteID] = r
	}
	addStop := func(id int) {
		if s, ok := stopByID[id]; ok && id != 0 {
			resp.Stops[strconv.Itoa(id)] = planStop{Name: s.StopName, Lat: s.StopLat, Lon: s.StopLon}
		}
	}

	for _, o := range options {
		po := planOption{Transfers: max(0, o.Rides-1), WalkM: o.WalkMeters}
		for _, r := range o.Runs {
			pr := planRun{Depart: r.Depart, Arrive: r.Arrive, Rides: []planRide{}}
			for _, ride := range r.Rides {
				pr.Rides = append(pr.Rides, planRide{RouteID: ride.RouteID, TripID: ride.Key, Depart: ride.Depart, Arrive: ride.Arrive, Live: ride.Live, VehicleID: ride.VehicleID})
			}
			po.Runs = append(po.Runs, pr)
		}
		var key []string
		ride := 0
		for _, l := range o.Legs {
			leg := planLeg{Kind: "walk", From: l.FromStop, To: l.ToStop, Meters: l.Meters, Seconds: l.Secs}
			addStop(l.FromStop)
			addStop(l.ToStop)
			if !l.Ride {
				leg.Path = pointsPolyline(l.Path)
				po.Legs = append(po.Legs, leg)
				continue
			}
			leg.Kind, leg.Passed = "ride", l.Passed
			for _, id := range l.Passed {
				addStop(id)
			}
			for _, r := range po.Runs {
				if id := r.Rides[ride].RouteID; !slices.Contains(leg.Lines, id) {
					leg.Lines = append(leg.Lines, id)
				}
			}
			for _, id := range leg.Lines {
				if r, ok := routeByID[id]; ok {
					color := r.RouteColor
					if color == "" {
						color = models.FallbackRouteColor
					}
					resp.Lines[strconv.Itoa(id)] = planLine{ShortName: r.RouteShortName, LongName: r.RouteLongName, Color: color, Colorful: s.Colorful(r.RouteShortName), Type: r.RouteType}
				}
			}
			first := po.Runs[0].Rides[ride]
			leg.Seconds = first.Arrive - first.Depart
			leg.Path = s.ridePolyline(first.TripID, l, stopByID)
			stops := fmt.Sprintf("%d>%d", l.FromStop, l.ToStop)
			if l.OwnTicket {
				stops += "t"
			}
			key = append(key, stops)
			po.Legs = append(po.Legs, leg)
			ride++
		}
		po.Key = strings.Join(key, "|")
		if o.Rides == 0 {
			po.Key = "walk"
		}
		resp.Options = append(resp.Options, po)
	}
	return nil
}

// ridePolyline is the line's shape between the two stops, or straight through its stops without one.
func (s *Service) ridePolyline(tripID string, l router.Leg, stopByID map[int]models.Stop) string {
	if shape, ok := s.timing.Ride(tripID, l.FromStop, l.ToStop); ok {
		return geo.EncodePolyline(shape, 5)
	}
	var points []models.Shape
	for _, id := range append(append([]int{l.FromStop}, l.Passed...), l.ToStop) {
		stop := stopByID[id]
		points = append(points, models.Shape{ShapePtLat: stop.StopLat, ShapePtLon: stop.StopLon})
	}
	return geo.EncodePolyline(points, 5)
}

func pointsPolyline(path []router.Point) string {
	points := make([]models.Shape, len(path))
	for i, p := range path {
		points[i] = models.Shape{ShapePtLat: p.Lat, ShapePtLon: p.Lon}
	}
	return geo.EncodePolyline(points, 5)
}

type plannerUnavailableError struct {
	err error
}

func (e plannerUnavailableError) Error() string { return e.err.Error() }

func (e plannerUnavailableError) Unwrap() error { return e.err }

func parsePlanCoords(c fiber.Ctx) (fromLat, fromLng, toLat, toLng float64, err error) {
	fromLatS := c.Query("from_lat")
	fromLngS := c.Query("from_lng")
	toLatS := c.Query("to_lat")
	toLngS := c.Query("to_lng")
	if fromLatS == "" || fromLngS == "" || toLatS == "" || toLngS == "" {
		return 0, 0, 0, 0, errors.New("from_lat, from_lng, to_lat, to_lng are required")
	}
	if fromLat, err = strconv.ParseFloat(fromLatS, 64); err != nil {
		return 0, 0, 0, 0, errors.New("invalid from_lat")
	}
	if fromLng, err = strconv.ParseFloat(fromLngS, 64); err != nil {
		return 0, 0, 0, 0, errors.New("invalid from_lng")
	}
	if toLat, err = strconv.ParseFloat(toLatS, 64); err != nil {
		return 0, 0, 0, 0, errors.New("invalid to_lat")
	}
	if toLng, err = strconv.ParseFloat(toLngS, 64); err != nil {
		return 0, 0, 0, 0, errors.New("invalid to_lng")
	}
	if !isValidLat(fromLat) || !isValidLng(fromLng) || !isValidLat(toLat) || !isValidLng(toLng) {
		return 0, 0, 0, 0, errors.New("coordinates out of valid range")
	}
	return fromLat, fromLng, toLat, toLng, nil
}

// time is RFC3339 or local "2006-01-02T15:04"; empty means now.
func parsePlanTime(c fiber.Ctx, loc *time.Location) (time.Time, bool, error) {
	timeStr := strings.TrimSpace(c.Query("time"))
	arriveBy := strings.EqualFold(strings.TrimSpace(c.Query("arrive_by")), "true") ||
		c.Query("arrive_by") == "1"

	if timeStr == "" {
		return time.Time{}, arriveBy, nil
	}

	if t, err := time.Parse(time.RFC3339, timeStr); err == nil {
		return t.In(loc), arriveBy, nil
	}
	if t, err := time.ParseInLocation("2006-01-02T15:04", timeStr, loc); err == nil {
		return t, arriveBy, nil
	}
	if t, err := time.ParseInLocation("2006-01-02T15:04:05", timeStr, loc); err == nil {
		return t, arriveBy, nil
	}
	return time.Time{}, false, errors.New("invalid time (expected RFC3339 or 2006-01-02T15:04)")
}

func isValidLat(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= -90 && v <= 90
}

func isValidLng(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= -180 && v <= 180
}
