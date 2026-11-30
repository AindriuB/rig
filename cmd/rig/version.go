package main

// version is rig's semantic version. A caller that depends on rig, such as
// an installer script, compares it with the minimum it needs. Raise the
// minor for a new command, flag, JSON field, config key or workflow key, and
// the major for removing or renaming one, or changing an exit code's meaning
// or a JSON field's type. See docs/release.md#compatibility.
const version = "0.10.0"
