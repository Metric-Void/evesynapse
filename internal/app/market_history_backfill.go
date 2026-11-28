package app

// The one-time market history backfill: `evesynapse
// -backfill-market-history` reads EVE Ref's daily archive of CCP's own
// market history (the rows ESI's /markets/{region}/history/ answers)
// for up to marketDailyKeepDays days, so every region's charts and
// traded figures start with a year of history instead of waiting for
// the history lane to fetch each pair. Only CCP's columns are taken:
// day, region, item, average, highest, lowest, volume and order count.
// A row already stored is kept, so a day ESI gave us wins over the
// archive's copy and a second run adds nothing.

import (
	"compress/bzip2"
	"context"
	"encoding/csv"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/store"
)

const (
	// marketHistoryArchiveURL is EVE Ref's market history archive:
	// {base}/{YYYY}/market-history-{YYYY-MM-DD}.csv.bz2, one file a day.
	marketHistoryArchiveURL = "https://data.everef.net/market-history"
	// marketHistoryBackfillBatch is how many rows one insert carries.
	marketHistoryBackfillBatch = 5000
)

// RunBackfillMarketHistory implements `evesynapse
// -backfill-market-history [-days N] [-dir folder]`: it imports the
// archive's days, newest first, from EVE Ref or from a folder already
// holding its files, then refreshes each region's traded figures from
// the stored history. Safe while the server runs: it only adds rows.
func RunBackfillMarketHistory(args []string, cfg Config, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("backfill-market-history", flag.ContinueOnError)
	fs.SetOutput(stderr)
	days := fs.Int("days", marketDailyKeepDays, "how many days back from yesterday to import")
	dir := fs.String("dir", "", "read the daily .csv.bz2 files from this folder instead of downloading them")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 || *days < 1 {
		fmt.Fprintln(stderr, "Usage: evesynapse -backfill-market-history [-days N] [-dir folder]")
		return 2
	}
	conn, pool, err := store.Open(context.Background(), cfg.databaseURL)
	if err != nil {
		fmt.Fprintf(stderr, "Couldn't open the EveSynapse database: %v\n", err)
		return 1
	}
	defer conn.Close()
	defer pool.Close()
	app := &Application{cfg: cfg, queries: db.New(pool), db: conn, pool: pool}
	ctx := context.Background()

	open := archiveDayFromWeb(&http.Client{Timeout: 2 * time.Minute})
	if *dir != "" {
		open = archiveDayFromDir(*dir)
	}
	yesterday := time.Now().UTC().AddDate(0, 0, -1)
	total, missing := 0, 0
	for i := 0; i < *days; i++ {
		day := yesterday.AddDate(0, 0, -i).Format("2006-01-02")
		added, err := app.importArchiveDay(ctx, open, day)
		if errors.Is(err, errArchiveDayMissing) {
			missing++
			continue
		}
		if err != nil {
			fmt.Fprintf(stderr, "%s: %v\n", day, err)
			return 1
		}
		total += added
		fmt.Fprintf(stdout, "%s: %d new rows\n", day, added)
	}
	// The made-up regions' history rebuilds its whole year from the
	// new days on the history lane's next pass.
	if _, err := app.db.ExecContext(ctx, `DELETE FROM market_fetch_state WHERE kind = $1`, aggregateHistorySeedKind); err != nil {
		fmt.Fprintf(stderr, "Couldn't mark the aggregate history for rebuilding: %v\n", err)
		return 1
	}
	regions, err := app.refreshAfterHistoryBackfill(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "History imported, but refreshing the traded figures failed: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Imported %d new history rows over %d days (%d days not in the archive); refreshed traded figures in %d regions.\n",
		total, *days, missing, regions)
	return 0
}

// errArchiveDayMissing is a day the archive has no file for.
var errArchiveDayMissing = errors.New("no archive file for the day")

// archiveDayOpener opens one day's .csv.bz2 file, or returns
// errArchiveDayMissing.
type archiveDayOpener func(ctx context.Context, day string) (io.ReadCloser, error)

func archiveDayFromWeb(client *http.Client) archiveDayOpener {
	return func(ctx context.Context, day string) (io.ReadCloser, error) {
		url := fmt.Sprintf("%s/%s/market-history-%s.csv.bz2", marketHistoryArchiveURL, day[:4], day)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "EveSynapse market history backfill")
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode == http.StatusNotFound {
			resp.Body.Close()
			return nil, errArchiveDayMissing
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return nil, fmt.Errorf("archive answered %s", resp.Status)
		}
		return resp.Body, nil
	}
}

func archiveDayFromDir(dir string) archiveDayOpener {
	return func(ctx context.Context, day string) (io.ReadCloser, error) {
		f, err := os.Open(filepath.Join(dir, "market-history-"+day+".csv.bz2"))
		if errors.Is(err, os.ErrNotExist) {
			return nil, errArchiveDayMissing
		}
		return f, err
	}
}

// importArchiveDay imports one day's archive file.
func (app *Application) importArchiveDay(ctx context.Context, open archiveDayOpener, day string) (int, error) {
	body, err := open(ctx, day)
	if err != nil {
		return 0, err
	}
	defer body.Close()
	return app.importMarketHistoryCSV(ctx, bzip2.NewReader(body))
}

// importMarketHistoryCSV stores an archive day's rows for regions with
// a market (K-space and the global market), reading columns by the
// header's names, and reports how many rows were new.
func (app *Application) importMarketHistoryCSV(ctx context.Context, r io.Reader) (int, error) {
	cr := csv.NewReader(r)
	cr.ReuseRecord = true
	header, err := cr.Read()
	if err != nil {
		return 0, fmt.Errorf("read header: %w", err)
	}
	col := map[string]int{}
	for i, name := range header {
		col[name] = i
	}
	for _, name := range []string{"date", "region_id", "type_id", "average", "highest", "lowest", "volume", "order_count"} {
		if _, ok := col[name]; !ok {
			return 0, fmt.Errorf("the file has no %s column", name)
		}
	}
	var batch db.InsertMarketHistoryBackfillParams
	added := 0
	flush := func() error {
		if len(batch.RegionIds) == 0 {
			return nil
		}
		n, err := app.queries.InsertMarketHistoryBackfill(ctx, batch)
		if err != nil {
			return err
		}
		added += int(n)
		batch = db.InsertMarketHistoryBackfillParams{}
		return nil
	}
	for {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return added, fmt.Errorf("read row: %w", err)
		}
		regionID, err1 := strconv.ParseInt(rec[col["region_id"]], 10, 64)
		typeID, err2 := strconv.ParseInt(rec[col["type_id"]], 10, 64)
		if err1 != nil || err2 != nil || typeID <= 0 || !(regionID < 11000000 || regionID == globalMarketRegion) {
			continue
		}
		avg, e1 := strconv.ParseFloat(rec[col["average"]], 64)
		hi, e2 := strconv.ParseFloat(rec[col["highest"]], 64)
		lo, e3 := strconv.ParseFloat(rec[col["lowest"]], 64)
		vol, e4 := strconv.ParseInt(rec[col["volume"]], 10, 64)
		orders, e5 := strconv.ParseInt(rec[col["order_count"]], 10, 64)
		day := rec[col["date"]]
		if e1 != nil || e2 != nil || e3 != nil || e4 != nil || e5 != nil || len(day) != len("2006-01-02") {
			continue
		}
		batch.RegionIds = append(batch.RegionIds, regionID)
		batch.TypeIds = append(batch.TypeIds, typeID)
		batch.Dates = append(batch.Dates, day)
		batch.Averages = append(batch.Averages, avg)
		batch.Highests = append(batch.Highests, hi)
		batch.Lowests = append(batch.Lowests, lo)
		batch.Volumes = append(batch.Volumes, vol)
		batch.OrderCounts = append(batch.OrderCounts, orders)
		if len(batch.RegionIds) >= marketHistoryBackfillBatch {
			if err := flush(); err != nil {
				return added, err
			}
		}
	}
	return added, flush()
}

// refreshAfterHistoryBackfill runs the refreshes history ingest runs,
// once per swept region over every item it has a stats row for: the
// traded volume and price figures, then the hubs' ranked movers. It
// reports how many regions it refreshed.
func (app *Application) refreshAfterHistoryBackfill(ctx context.Context) (int, error) {
	regions := append([]int64{globalMarketRegion}, app.marketAllRegions(ctx)...)
	done := 0
	for _, regionID := range regions {
		rows, err := app.queries.ListMarketRegionAvgVolumes(ctx, regionID)
		if err != nil {
			return done, err
		}
		if len(rows) == 0 {
			continue
		}
		ids := make([]int64, len(rows))
		for i, r := range rows {
			ids[i] = r.TypeID
		}
		if _, err := app.queries.RefreshMarketRegionStatAvgVolumes(ctx, db.RefreshMarketRegionStatAvgVolumesParams{RegionID: regionID, TypeIds: ids}); err != nil {
			return done, fmt.Errorf("region %d: %w", regionID, err)
		}
		if storesHubExtras(regionID) {
			if err := app.refreshMarketMoversRanked(ctx, regionID, time.Now().UTC()); err != nil {
				return done, fmt.Errorf("region %d movers: %w", regionID, err)
			}
		}
		done++
	}
	return done, nil
}
