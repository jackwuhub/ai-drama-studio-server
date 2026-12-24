// Package upstream defines shared upstream interfaces.
package upstream

import "context"

type Catalog interface {
	FetchCatalog(context.Context) ([]byte, error)
	FetchModelIDs(context.Context) ([]string, error)
}
