package memstore_test

import (
	"testing"

	"github.com/hblabs-co/kit/core/docstore"
	"github.com/hblabs-co/kit/core/docstore/memstore"
	"github.com/hblabs-co/kit/core/docstore/storetest"
)

func TestConformance(t *testing.T) {
	storetest.Run(t, func(*testing.T) docstore.Store { return memstore.New() })
}
