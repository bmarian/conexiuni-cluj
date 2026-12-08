package transit

import (
	"conexiuni-cluj/database"
	"conexiuni-cluj/models"
	"database/sql"
	"time"
)

func (d *Data) UseHiddenStops(seed []int) error {
	if err := d.store.SeedHiddenStops(seed, time.Now()); err != nil {
		return err
	}
	return d.readHiddenStops()
}

func (d *Data) readHiddenStops() error {
	ids, err := d.store.ReadHiddenStops()
	if err != nil {
		return err
	}
	d.hidden.store(ids)
	return nil
}

func (d *Data) SetStopsHidden(ids []int, hidden bool) error {
	if err := d.store.SaveHiddenStops(ids, hidden, time.Now()); err != nil {
		return err
	}
	return d.readHiddenStops()
}

func (d *Data) HiddenStops() []int { return d.hidden.sorted() }

func (d *Data) StopHidden(id int) bool { return d.hidden.has(id) }

// Rows in trip and stop order; the next stop takes over a hidden stop's time.
func (d *Data) Passenger(rows []models.StopTime) []models.StopTime {
	hidden := d.hidden.all()
	if len(hidden) == 0 {
		return rows
	}
	out := make([]models.StopTime, 0, len(rows))
	trip, carried := "", 0.0
	for _, st := range rows {
		if st.TripID != trip {
			trip, carried = st.TripID, 0
		}
		if hidden[st.StopID] {
			carried += st.OffsetArrivalTime
			continue
		}
		st.OffsetArrivalTime += carried
		carried = 0
		out = append(out, st)
	}
	return out
}

// Buses leave a depot on the timetable's time from the first stop people can board.
func (d *Data) timetableStarts() (map[string]int, error) {
	out := map[string]int{}
	hidden := d.hidden.all()
	if len(hidden) == 0 {
		return out, nil
	}
	calls, err := d.TripStops()
	if err != nil {
		return nil, err
	}
	byTrip := map[string][]int{}
	for _, c := range calls {
		byTrip[c.TripID] = append(byTrip[c.TripID], c.StopID)
	}
	for trip, trail := range byTrip {
		first := 0
		for first < len(trail) && hidden[trail[first]] {
			first++
		}
		if first > 0 && first < len(trail) {
			out[trip] = first
		}
	}
	return out, nil
}

func (d *Data) RoutesAtStops(ids []int) (map[int][]int, error) {
	out := make(map[int][]int, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	in, args := placeholders(ids)
	err := database.QueryEach(d.db, `
		SELECT DISTINCT ts.stop_id, t.route_id
		FROM trip_stops ts
		JOIN trips t ON t.trip_id = ts.trip_id
		WHERE ts.stop_id IN (`+in+`)
		ORDER BY t.route_id`, args, func(rows *sql.Rows) error {
		var stop, route int
		if err := rows.Scan(&stop, &route); err != nil {
			return err
		}
		out[stop] = append(out[stop], route)
		return nil
	})
	return out, err
}
