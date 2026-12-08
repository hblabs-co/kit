package membus_test

import (
	"testing"

	"github.com/hblabs-co/kit/core/bus"
	"github.com/hblabs-co/kit/core/bus/bustest"
	"github.com/hblabs-co/kit/core/bus/membus"
)

func TestConformance(t *testing.T) {
	bustest.Run(t, func(*testing.T) bus.Bus { return membus.New() })
}
