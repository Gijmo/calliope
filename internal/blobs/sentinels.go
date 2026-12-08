package blobs

import "errors"

var errBlobMintFailedContentKey = errors.New("blob mint failed: content-key conflict but no row matches the text")

var errBlobsGetBlobID = errors.New("blobs: get: blob id")

var errBlobID = errors.New("blob id")
