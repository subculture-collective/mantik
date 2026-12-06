package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"

	"git.subcult.tv/subculture-collective/mantik/internal/marketdata"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// runRTDSMFetch downloads one Philadelphia Fed RTDSM monthly-vintage workbook
// with a keyless GET and retains the exact response and its values. No
// credential or contact header is read or sent.
func runRTDSMFetch(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("rtdsm-fetch", flag.ContinueOnError)
	fs.SetOutput(errOut)
	var database, series string
	fs.StringVar(&database, "database-url", "", "explicit isolated PostgreSQL URL (required)")
	fs.StringVar(&series, "series", "", "accepted RTDSM series: EMPLOY, IPT or PCPI (required)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 || database == "" || series == "" {
		return errors.New("rtdsm-fetch requires database-url and series")
	}
	if _, ok := storage.RTDSMSeries[series]; !ok {
		return errors.New("rtdsm-fetch series must be EMPLOY, IPT or PCPI")
	}
	store, err := storage.OpenPostgres(ctx, database)
	if err != nil {
		return err
	}
	defer store.Close()
	receipt, err := marketdata.RetainRTDSM(ctx, store, marketdata.RTDSM{}, series)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(receipt)
}
