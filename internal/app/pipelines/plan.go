package pipelines

import (
	"context"
	"fmt"
	"github.com/jackc/pgx/v5"

	"evesynapse/internal/pipeline"
)

type planRow struct {
	TypeID                              int64
	Name                                string
	Final, Intermediate, Runs, Produced int64
	Made                                bool
	Options                             []routeOption
}

type routeOption struct {
	pipeline.Route
	Selected bool
}

// grossPlan is deliberately a bounded preview: explicitly selected routes,
// no inventory, efficiencies, facilities or manual state.
// All data comes from one stored SDE read transaction.
func (p page) grossPlan(ctx context.Context, job pipeline.Job) ([]planRow, error) {
	tx, err := p.PGPool().BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	gross, selected, err := pipeline.BuildJobGross(ctx, tx, p.UserID(ctx), job.ID)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(gross))
	var intermediateIDs []int64
	for _, row := range gross {
		ids = append(ids, row.TypeID)
		if row.Final == 0 && row.Intermediate > 0 {
			intermediateIDs = append(intermediateIDs, row.TypeID)
		}
	}
	options, err := pipeline.DiscoverRoutes(ctx, tx, intermediateIDs)
	if err != nil {
		return nil, err
	}
	made := map[int64]pipeline.Route{}
	for _, route := range selected {
		made[route.ProductID] = route
	}
	byProduct := map[int64][]routeOption{}
	for _, route := range options {
		byProduct[route.ProductID] = append(byProduct[route.ProductID], routeOption{Route: route, Selected: made[route.ProductID] == route})
	}
	names := map[int64]string{}
	rows, err := tx.Query(ctx, `SELECT type_id,name FROM sde_types WHERE type_id=ANY($1::bigint[])`, ids)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		var name string
		if err = rows.Scan(&id, &name); err != nil {
			break
		}
		names[id] = name
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		return nil, err
	}
	out := make([]planRow, 0, len(gross))
	for _, row := range gross {
		name := names[row.TypeID]
		if name == "" {
			name = fmt.Sprintf("Type #%d", row.TypeID)
		}
		_, isMade := made[row.TypeID]
		out = append(out, planRow{TypeID: row.TypeID, Name: name, Final: row.Final, Intermediate: row.Intermediate, Runs: row.Runs, Produced: row.Produced, Made: isMade, Options: byProduct[row.TypeID]})
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return out, nil
}
