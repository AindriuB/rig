package main

// version is rig's semantic version. A caller that depends on rig, such as
// an installer script, compares it with the minimum it needs. Raise the
// minor for a new command, flag, JSON field, config key or workflow key, and
// the major for removing or renaming one, changing an exit code's meaning or a
// JSON field's type, removing or reordering --format markdown sections,
// changing the kit-task marker format, or making a loading workflow file fail.
// Stable: commands and flags, exit codes, --json fields, --format markdown,
// the kit-task marker, config keys and scopes, the workflow file format. Text
// output is not covered except the design.md "Stable text output" lines and the
// rig help --all text. See docs/release.md#compatibility.
const version = "0.10.0"
