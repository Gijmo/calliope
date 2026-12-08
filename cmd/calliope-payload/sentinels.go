package main

import "errors"

var errPlatform = errors.New("platform")

var errPayloadMalformed = errors.New("payload malformed")

var errChaosRepoNotFoundAt = errors.New("chaos repo not found at")

var errPgFetchHTTP = errors.New("pg fetch: HTTP")

var errNoTxzInsideTheZonky = errors.New("no .txz inside the zonky jar")
