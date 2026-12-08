package main

import "errors"

var errCalliopeDatabaseURLIsRequired = errors.New("calliope: DATABASE_URL is required for the pg backend; set it, or " +
	"select a backend explicitly via CALLIOPE_MCP_BACKEND")
