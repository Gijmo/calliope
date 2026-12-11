package main

import "git.notusmi.com/rob/stellar-core-go/mcpserve"

// robTierRows are the step-up rows calliope publishes: the verbs that write
// Rob's notes, each attributed to a human. calliope is also a personal-history
// star (foundry-dies policy/personal_history): it holds Rob's own writing. The
// REST door, marked in options, publishes x-personal-history and refuses every
// human who is not Rob before any route runs
// (STELLAR_PERSONAL_HISTORY_GUARD=off is the rollback).
func robTierRows() map[string][]mcpserve.RobTierRow {
	attributed := []mcpserve.RobTierRow{{Tier: mcpserve.RobTierAttributed, Class: mcpserve.RobClassHuman}}

	return map[string][]mcpserve.RobTierRow{
		"create_note":     attributed,
		"delete_note":     attributed,
		"move_blocks":     attributed,
		"restore_note":    attributed,
		"set_properties":  attributed,
		"write_container": attributed,
	}
}
