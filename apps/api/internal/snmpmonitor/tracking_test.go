package snmpmonitor

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/deranjer/vigara/internal/synology"
	"github.com/jackc/pgx/v5"
)

func TestTrackedCounterRatesSkipDiscontinuities(t *testing.T) {
	start := time.Unix(10_000, 0)
	prior := "18446744073709551555"
	bits := 64
	tracker := trackedReading{priorCounter: &prior, priorBits: &bits, priorAt: &start}
	for _, test := range []struct {
		name    string
		counter synology.Counter
		elapsed time.Duration
		rate    float64
		ok      bool
	}{
		{"full-width delta", synology.Counter{Value: ^uint64(0), Bits: 64}, time.Minute, 1, true},
		{"same", synology.Counter{Value: ^uint64(0) - 60, Bits: 64}, time.Minute, 0, true},
		{"reset or wrap", synology.Counter{Value: 0, Bits: 64}, time.Minute, 0, false},
		{"width changed", synology.Counter{Value: 1, Bits: 32}, time.Minute, 0, false},
		{"gap", synology.Counter{Value: ^uint64(0), Bits: 64}, 6 * time.Minute, 0, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got, ok := counterRate(tracker, test.counter, start.Add(test.elapsed)); got != test.rate || ok != test.ok {
				t.Fatalf("got rate=%v ok=%v; want rate=%v ok=%v", got, ok, test.rate, test.ok)
			}
		})
	}
}

type numericFixture map[string]synology.NumericValue

func (f numericFixture) ReadNumeric(_ context.Context, oids []string) (map[string]synology.NumericValue, error) {
	result := make(map[string]synology.NumericValue, len(oids))
	for _, oid := range oids {
		if value, ok := f[oid]; ok {
			result[oid] = value
		}
	}
	return result, nil
}

func TestPollTrackedRecordsGaugeAndDurableCounter(t *testing.T) {
	database := os.Getenv("VIGIRA_TEST_DATABASE_URL")
	if database == "" {
		t.Skip("set VIGIRA_TEST_DATABASE_URL to run PostgreSQL integration tests")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `
   CREATE TEMP TABLE synology_tracked_metrics (
     id text, device_id text, oid text, metric_name text, kind text, unit text,
     prior_counter text, prior_bits smallint, prior_at timestamptz, enabled boolean
   );
   INSERT INTO synology_tracked_metrics(id,device_id,oid,metric_name,kind,unit,enabled) VALUES
     ('g','nas','.1.2.1','power','gauge','W',true),
     ('c','nas','.1.2.2','bytes','counter','By',true),
     ('d','nas','.1.2.3','paused','gauge','W',false)
 `); err != nil {
		t.Fatal(err)
	}

	values := numericFixture{
		".1.2.1": {Gauge: 25},
		".1.2.2": {Counter: &synology.Counter{Value: 500, Bits: 64}},
		".1.2.3": {Gauge: 10},
	}
	start := time.Unix(20000, 0).UTC()
	first, err := pollTracked(ctx, tx, "nas", values, start)
	if err != nil || len(first) != 1 || first[0].Name != "power" || first[0].Value != 25 {
		t.Fatalf("unexpected first poll: %+v, %v", first, err)
	}
	values[".1.2.2"] = synology.NumericValue{Counter: &synology.Counter{Value: 620, Bits: 64}}
	second, err := pollTracked(ctx, tx, "nas", values, start.Add(time.Minute))
	if err != nil || len(second) != 2 || second[1].Name != "bytes" || second[1].Unit != "By/s" || second[1].Value != 2 {
		t.Fatalf("unexpected rate poll: %+v, %v", second, err)
	}
}
