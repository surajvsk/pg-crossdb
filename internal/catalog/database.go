package catalog

import (
	"github.com/surajvsk/pg-crossdb/internal/connector"
)

// DatabaseEntry describes a registered remote database alias in the catalog.
type DatabaseEntry struct {
	Alias         string
	DefaultSchema string
	Connector     connector.Connector
}
