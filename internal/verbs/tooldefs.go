package verbs

import (
	"maps"

	"git.notusmi.com/rob/stellar-core-go/star/verb"
)

// toolDef is a verb's advertised identity: its title, description and what a
// call does to state. bodyRead is a read whose arguments ride a POST body: a
// list of ids does not fit a query.
type toolDef struct {
	title, description                string
	readOnly, destructive, idempotent bool
	bodyRead                          bool
}

// class is what a call does to state: a read, a destroy or a mutation.
func (d toolDef) class() verb.OpClass {
	switch {
	case d.readOnly:
		return verb.Read
	case d.destructive:
		return verb.Destroy
	default:
		return verb.Mutation
	}
}

// ops is the method override of a read served over POST, else none.
func (d toolDef) ops() map[string]verb.OpClass {
	if !d.bodyRead {
		return nil
	}

	return map[string]verb.OpClass{"": verb.Mutation}
}

// defs is every verb calliope can register, by name.
func defs() map[string]toolDef {
	out := map[string]toolDef{}
	maps.Copy(out, verbDefs1())
	maps.Copy(out, verbDefs2())
	maps.Copy(out, verbDefs3())
	maps.Copy(out, verbDefs4())
	maps.Copy(out, verbDefs5())

	return out
}

func verbDefs1() map[string]toolDef {
	return map[string]toolDef{
		"blob_census": {
			title: "The blob census (mark-and-sweep GC)",
			description: "F7 (Git for Ideas): the reachability census with the roles swapped — the blob " +
				"store asks, each tenant graph reports the blob ids its LOG holds. A census " +
				"with ANY reporter missing is incomplete and reaps nothing. Mark-and-sweep: a " +
				"complete census marks the unheld; execute=true reaps only ids a PREVIOUS " +
				"complete census already marked and that are still unheld (the grace window for " +
				"saves in flight). Facts naming absent blobs are reported dangling, never " +
				"fixed. Held is the log, so only never-referenced orphans ever reap.",
			readOnly: false, destructive: true, idempotent: false,
		},
		"container_history": {
			title: "A container's history (the graph's transactions)",
			description: "042 F5 (Git for Ideas): every transaction that touched the container or any " +
				"slot it EVER held (the door's log closure over tree_member — removed members' " +
				"edits stay reachable), ascending, with authors and timestamps. No revision " +
				"table: history IS the graph. Reconstruct any moment with " +
				"read_container(as_of_tx).",
			readOnly: true, destructive: false, idempotent: true,
		},
		"copy_reference": {
			title: "Compound copy-reference",
			description: "024/F1: the compound reference for a note — a human-readable wikilink plus the " +
				"resolvable address, `[[<title>]] (<node id>)`. The title is the node's graph " +
				"name; the id half is the full node token (the address of record — resolvable " +
				"by read_body et al.). Unknown node → a not_found refusal.",
			readOnly: true, destructive: false, idempotent: true,
		},
		createNote: {
			title: "Create a note (the note-native mint)",
			description: "C8: mint a Note-kind identity node on the notes graph through the gated " +
				"two-admit path (createNode, then hasName/hasType/parent edges), auto-parenting " +
				"to the invisible 'Notes' root when no parent is named — orphan-safe, " +
				"idempotent on (Note, title), with heal-on-reuse for interrupted mints. tags[] " +
				"is accepted and forward-carried (the hasTag write is C9's). Returns {node_id, " +
				"created}; refusals (bad_args / admit_refused / suppressed_exists — the title " +
				"belongs to a suppressed note, whose id it names; restore_note brings it back).",
			readOnly: false, destructive: false, idempotent: true,
		},
		"delete_note": {
			title: "Delete notes (suppress; purge on request)",
			description: "Take Note nodes off every listing. By default (purge=false) a note is " +
				"SUPPRESSED: it keeps every fact and gains the literal suppressed=true, which " +
				"hides it from list_by_tag, list_tags, search and look; read_container by its " +
				"own id still answers, and restore_note undoes it. A note already suppressed " +
				"answers already_suppressed. purge=true instead retracts every current outbound " +
				"and inbound fact, each block slot's facts, and the tag-mirror rows; history " +
				"keeps the retracted facts and blobs are left to the census. dry_run defaults " +
				"to TRUE and reports what would change. Takes up to 100 ids. In both modes the " +
				"whole call refuses, writing nothing, on a non-Note, a protected note " +
				"(archived, or claimed by another star) or a parent of a note outside the call. " +
				"A purge also refuses (has_placements) a note holding a block that slots " +
				"outside the call place, unless placements is \"orphan\". A note with no current " +
				"facts answers not_found.",
			readOnly: false, destructive: true, idempotent: true,
		},
	}
}

func verbDefs5() map[string]toolDef {
	return map[string]toolDef{
		"dissolve_note": {
			title: "Dissolve — promote one container into the constellation",
			description: "F9: per-note promotion, human-chosen (the inversion that retired C6's bulk " +
				"sweep). Lands the container's blocks as ONE generation on its note (identity = " +
				"source_path, the F6 key), reconciles the provenance attributes and " +
				"materialises inline tags as hasTag edges. Identical content is a no-op; " +
				"changed content is a superseding generation — history keeps the old " +
				"(last-write-wins under append-only history). Returns { node_id, created, " +
				"generation }.",
			readOnly: false, destructive: false, idempotent: true,
		},
	}
}

func verbDefs2() map[string]toolDef {
	return map[string]toolDef{
		"export_note": {
			title: "Export a container to markdown (one-way)",
			description: "F14 (the A5 fork closes): project a container's blocks to clean markdown for " +
				"git and grep — blocks byte-verbatim, in order, joined with the dialect's block " +
				"separator. Markdown is an EXPORT here, never the interchange format or the " +
				"source of truth. Handle: container_id, or source_path (the note's identity " +
				"name). Returns { container_id, markdown, block_count }; a miss is a not_found " +
				"refusal.",
			readOnly: true, destructive: false, idempotent: true,
		},
		"file_revisions": {
			title: "Read the file-revision archive",
			description: "FROZEN ARCHIVE (F7 scoping): the git-for-ideas record re-homed from phdb — " +
				"read-only history, never a live write surface: revisions by file_path / repo / " +
				"id, newest first. Blob shas are pointers into the vault's git repo. Returns { " +
				"revisions: [...] }.",
			readOnly: true, destructive: false, idempotent: true,
		},
		"list_by_tag": {
			title: "Notes carrying a tag",
			description: "C9: the server-side tag slice — the notes-graph nodes carrying hasTag == the " +
				"(lowercase-normalized) tag, over the graph's indexed point lookup, suppressed " +
				"notes left out unless include_suppressed. Returns {tag, node_ids}.",
			readOnly: true, destructive: false, idempotent: true,
		},
		"list_tags": {
			title: "The distinct tag set",
			description: "C9: every tag Calliope has written, with carrier counts — the picker's chip " +
				"source. Suppressed notes are not counted. Returns {tags: [{tag, count}]}.",
			readOnly: true, destructive: false, idempotent: true,
		},
		"look": {
			title: "Read the focus register",
			description: "028/F5: the attention pointer — the current focus Rob's editor last emitted (a " +
				"capture-time-resolved block pointer), with an honest drift verdict against the " +
				"live block: none / drifted (current_text included) / gone. No focus yet " +
				"answers { focus: null }, not an error. Reading never mutates.",
			readOnly: true, destructive: false, idempotent: true,
		},
		"materialize_note": {
			title: "Materialize — land a remote container locally",
			description: "F9: the inverse of Dissolve — one read serving everything the local window " +
				"needs to write the file: the blocks in order, the tags, and the provenance " +
				"attributes. Handle: container_id, or source_path (the note's identity name). A " +
				"miss is a not_found refusal.",
			readOnly: true, destructive: false, idempotent: true,
		},
	}
}

func verbDefs3() map[string]toolDef {
	return map[string]toolDef{
		"move_blocks": {
			title: "Move blocks between containers (one graph transaction)",
			description: "Move block slots from one container to another of the SAME tenant in ONE graph " +
				"transaction. The slots keep their token, blob and facts; they land contiguous, " +
				"in their original relative order, at position (end by default, start, or after " +
				"a slot already in `to`). Every slot must be a member of `from` now, else the " +
				"whole batch refuses (not_found); a changed source, destination or position " +
				"refuses conflict. container_history reaches a moved slot from both containers.",
			readOnly: false, destructive: true, idempotent: false,
		},
		"read_container": {
			title: "Read a container (ordered blocks, optionally as-of)",
			description: "042 F5 (Git for Ideas): resolve a container's tree and fetch its prose in ONE " +
				"batched blob lookup — blocks in position order. as_of_tx reads the container " +
				"as it stood at that transaction (members since removed included). A tree fact " +
				"naming an absent blob surfaces as dangling (text null) — reported, never " +
				"fabricated. A placement block (one that references another slot) carries ref " +
				"{slot, container} and reads its origin's blob_id and text, as of the same " +
				"transaction; an orphaned placement is dangling with ref kept.",
			readOnly: true, destructive: false, idempotent: true,
		},
		"read_containers": {
			title: "Read many containers at once (ordered blocks, batched)",
			description: "Batch read_container at HEAD: up to 500 containers in one tree query and ONE " +
				"blob lookup — never N calls. Each container answers its revision (sha256 over " +
				"the ordered slot:blobId pairs plus the frontmatter), its frontmatter (or null) " +
				"and its blocks in position order, dangling surfaced exactly as read_container " +
				"does. texts=false skips the blob fetch and answers text null. An id with no " +
				"tree and no frontmatter is listed in missing. Fewer than 1 or more than 500 " +
				"ids is refused as bad_args; a repeated id is read once.",
			readOnly: true, destructive: false, idempotent: true, bodyRead: true,
		},
		"restore_note": {
			title: "Restore suppressed notes",
			description: "Undo delete_note's default suppress: retract each note's suppressed=true " +
				"marker and nothing else, so the note returns to every listing with its edges " +
				"as they were. A note that was never suppressed answers not_suppressed. A " +
				"PURGED note cannot be restored here (its facts were retracted; history keeps " +
				"them, read_container(as_of_tx) still reads it) and answers not_found. Takes up " +
				"to 100 ids; a non-Note or a protected note refuses the call, writing nothing.",
			readOnly: false, destructive: false, idempotent: true,
		},
		"revision_deltas": {
			title: "Read a revision's triple deltas",
			description: "FROZEN ARCHIVE (F7 scoping): the frontmatter/link evolution record for one " +
				"revision — denormalized (subject, predicate, object) labels, in stored order. " +
				"Returns { deltas: [...] }.",
			readOnly: true, destructive: false, idempotent: true,
		},
		search2: {
			title: "Search bodies",
			description: "Findability F2: search(query, scope) — ranked hits with snippets over the " +
				"backend's corpus, RRF-fused across the available arms (full-text, semantic, " +
				"remote). Returns { hits: [{ id, snippet, score, arms }], arms_queried, arms_dark " +
				"} — a dark arm is NAMED, never hidden; no arms queried + arms dark means the " +
				"backend has no search provider (or no index yet), distinct from zero matches.",
			readOnly: true, destructive: false, idempotent: true,
		},
	}
}

func verbDefs4() map[string]toolDef {
	return map[string]toolDef{
		"set_properties": {
			title: "Set a note's properties (frontmatter as edges)",
			description: "Land a note's frontmatter on the graph: each named predicate's values become " +
				"exactly the given set (literals, or node tokens for resolved wikilinks); " +
				"unnamed predicates are untouched. tags[] ride the C9 explicit tag path; " +
				"frontmatter is the source YAML, kept verbatim as one literal so export_note " +
				"can reproduce it. retract:true removes exactly the named values (the revert " +
				"form). Idempotent — a re-run is a read. Returns {node_id, added, removed, " +
				"tags_added, tags_removed, tags_skipped, tx?}; refusals are not_a_note / " +
				"bad_args / admit_refused. Works on any node of kind Note whatever its hasType " +
				"(Note, Law, Governance, ...); tags[] only land for hasType=Note and are " +
				"otherwise reported in tags_skipped.",
			readOnly: false, destructive: true, idempotent: true,
		},
		"tag_seed_read": {
			title: "aglaia's tag-style seed",
			description: "The tag_styles list (tag=hue:icon) a browser merges under the user's own " +
				"setting, read per call from AGLAIA_TAG_SEED. No seed configured refuses " +
				"not_found: render tags uncoloured.",
			readOnly: true, destructive: false, idempotent: true,
		},
		"unpin": {
			title: "Remove one pin",
			description: "029/F6: clear one deliberate pin by its pin_id (as answered in look's pins[]). " +
				"The conversational 'clear pin 2'. Unknown id answers a not_found refusal; live " +
				"focus is untouched.",
			readOnly: false, destructive: true, idempotent: true,
		},
		writeContainer: {
			title: "Write a container (one graph transaction)",
			description: "Save a container as ONE graph transaction. Send EITHER ops " +
				"(add/update/reorder/remove; identical content nets out) OR replacements " +
				"(literal, case-sensitive find/replace applied server-side in order, optionally " +
				"to one slot; any expected_count miss refuses the whole batch as " +
				"count_mismatch, nothing written). Returns noop, the tx and, for replacements, " +
				"the counts.",
			readOnly: false, destructive: true, idempotent: false,
		},
		"writing_deltas_ingest": {
			title: "Ingest a batch of writing-delta events",
			description: "Produces each event onto aglaia.writing.deltas.v1, all or nothing, in one " +
				"broker call. bad_args (malformed, or an event breaks the topic's contract): " +
				"DROP the batch, it will never be accepted. backend_unavailable (the broker did " +
				"not take it): KEEP the batch and replay it.",
			readOnly: false, destructive: false, idempotent: false,
		},
	}
}
