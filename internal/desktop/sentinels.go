package desktop

import "errors"

var errBabychaos = errors.New("babychaos")

var errBabychaosOpenapiAnswered = errors.New("openapi.json answered")

var errBabychaosInitdbFailed = errors.New("babychaos: initdb failed (")
