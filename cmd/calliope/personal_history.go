package main

import "git.notusmi.com/rob/stellar-core-go/mcpserve"

// declarePersonalHistory marks calliope a personal-history star (foundry-dies policy/personal_history): it
// holds Rob's own writing. The REST door publishes x-personal-history and
// refuses every human who is not Rob before any route runs
// (STELLAR_PERSONAL_HISTORY_GUARD=off is the rollback).
func declarePersonalHistory() {
	mcpserve.DeclarePersonalHistory(Star)
	attributed := []mcpserve.RobTierRow{{Tier: mcpserve.RobTierAttributed, Class: mcpserve.RobClassHuman}}
	mcpserve.DeclareRobTier(Star, map[string][]mcpserve.RobTierRow{
		"create_note":     attributed,
		"delete_note":     attributed,
		"move_blocks":     attributed,
		"restore_note":    attributed,
		"set_properties":  attributed,
		"write_container": attributed,
	})
}
