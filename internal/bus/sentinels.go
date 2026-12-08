package bus

import "errors"

var errNotAChaosToken = errors.New("not a chaos token")

var errErosAnsweredNoContent = errors.New("eros answered no content")

var errErosAnsweredANonObject = errors.New("eros answered a non-object body")
