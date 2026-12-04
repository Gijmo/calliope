package pgdb

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/spiffe/go-spiffe/v2/svid/x509svid"

	"git.notusmi.com/rob/stellar-core-go/dbauth"
)

type noSVID struct{}

func (noSVID) SVID() (*x509svid.SVID, error) { return nil, errors.New("no svid in this test") }

var _ DB = (*pgxpool.Pool)(nil)

func TestOpenRefusesAnEmptyURL(t *testing.T) {
	if _, err := Open(context.Background(), "", noSVID{}); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("err = %v, want one naming the empty url", err)
	}
}

func TestOpenRefusesAnUnparsableURL(t *testing.T) {
	_, err := Open(context.Background(), "postgres://u@127.0.0.1:notaport/db", noSVID{})
	if err == nil || !strings.Contains(err.Error(), "pgdb: parse config") {
		t.Fatalf("err = %v, want pgdb: parse config", err)
	}
}

func TestOpenRefusesAModeThatDoesNotParseBeforeDialing(t *testing.T) {
	t.Setenv(dbauth.EnvMode, "svd")
	_, err := Open(context.Background(), "postgres://u@127.0.0.1:1/db?connect_timeout=1", noSVID{})
	if err == nil || !strings.Contains(err.Error(), "pgdb: configure") || !strings.Contains(err.Error(), dbauth.EnvMode) {
		t.Fatalf("err = %v, want pgdb: configure naming %s", err, dbauth.EnvMode)
	}
}

func TestOpenAConnectThatFailsIsNamedAndClosesThePool(t *testing.T) {
	t.Setenv(dbauth.EnvMode, "")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := Open(ctx, "postgres://u@127.0.0.1:1/db?connect_timeout=1", noSVID{})
	if err == nil || !strings.Contains(err.Error(), "pgdb: connect") {
		t.Fatalf("err = %v, want pgdb: connect", err)
	}
}
