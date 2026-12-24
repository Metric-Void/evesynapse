package pipeline

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/jackc/pgx/v5"
)

// PIFees is the account-owned Planetary Industry customs tax and courier fee
// assumption shared by Pipelines. CustomsPct is a percentage from 0 to 100.
// CourierISK is charged per CourierM3 cubic metres plus CourierPct percent of
// Jita sell. Zero fees are valid; the default denominator is 1 m³.
type PIFees struct {
	CustomsPct float64
	CourierISK float64
	CourierM3  float64
	CourierPct float64
}

func defaultPIFees() PIFees {
	return PIFees{CourierM3: 1}
}

func validPIFees(fees PIFees) error {
	finite := func(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }
	if !finite(fees.CustomsPct) || fees.CustomsPct < 0 || fees.CustomsPct > 100 {
		return fmt.Errorf("invalid PI customs tax")
	}
	if !finite(fees.CourierISK) || fees.CourierISK < 0 {
		return fmt.Errorf("invalid PI courier ISK")
	}
	if !finite(fees.CourierM3) || fees.CourierM3 <= 0 {
		return fmt.Errorf("invalid PI courier volume")
	}
	if !finite(fees.CourierPct) || fees.CourierPct < 0 {
		return fmt.Errorf("invalid PI courier percentage")
	}
	return nil
}

// LoadPIFees reads the owner's PI fee assumptions in the caller's transaction.
// A missing row yields the documented defaults: zero fees and a 1 m³ courier
// denominator. A non-positive owner is rejected like the other account
// settings loaders.
func LoadPIFees(ctx context.Context, tx pgx.Tx, userID int64) (PIFees, error) {
	if userID <= 0 {
		return PIFees{}, ErrNotFound
	}
	out := defaultPIFees()
	err := tx.QueryRow(ctx, `SELECT customs_pct,courier_isk,courier_m3,courier_pct
		FROM pipeline_pi_fees WHERE user_id=$1`, userID).
		Scan(&out.CustomsPct, &out.CourierISK, &out.CourierM3, &out.CourierPct)
	if errors.Is(err, pgx.ErrNoRows) {
		return defaultPIFees(), nil
	}
	if err != nil {
		return PIFees{}, err
	}
	if err := validPIFees(out); err != nil {
		return PIFees{}, fmt.Errorf("invalid stored PI fees: %w", err)
	}
	return out, nil
}

// SavePIFees stores the owner's PI fee assumptions in the caller's transaction.
// Values are validated in the application before the upsert so the handler and
// any other caller reject non-finite or negative values consistently.
func SavePIFees(ctx context.Context, tx pgx.Tx, userID int64, fees PIFees) error {
	if userID <= 0 {
		return ErrNotFound
	}
	if err := validPIFees(fees); err != nil {
		return err
	}
	var owner int64
	if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE id=$1 FOR UPDATE`, userID).Scan(&owner); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO pipeline_pi_fees
		(user_id,customs_pct,courier_isk,courier_m3,courier_pct)
		VALUES($1,$2,$3,$4,$5)
		ON CONFLICT (user_id) DO UPDATE SET
		customs_pct=EXCLUDED.customs_pct,courier_isk=EXCLUDED.courier_isk,
		courier_m3=EXCLUDED.courier_m3,courier_pct=EXCLUDED.courier_pct`,
		userID, fees.CustomsPct, fees.CourierISK, fees.CourierM3, fees.CourierPct)
	return err
}
