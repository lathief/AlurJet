package migrations

import "embed"

// FS embeds all versioned SQL migration files into the AlurJet binary.
//
//go:embed *.sql
var FS embed.FS
