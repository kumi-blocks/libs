package ids

import (
	"crypto/rand"
	"fmt"
	"io"
	"sync"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
)

const maxCounter = 0x0FFF

type Generator struct {
	mu      sync.Mutex
	clock   clock.Clock
	random  io.Reader
	lastMs  int64
	counter uint16
}

func NewGenerator(c clock.Clock) *Generator {
	return NewGeneratorWithRandom(c, rand.Reader)
}

func NewGeneratorWithRandom(c clock.Clock, random io.Reader) *Generator {
	return &Generator{clock: c, random: random}
}

func (g *Generator) NewV7() (UUID, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	var seed [2]byte
	nowMs := g.clock.Now().UnixMilli()
	switch {
	case nowMs > g.lastMs:
		if _, err := io.ReadFull(g.random, seed[:]); err != nil {
			return Nil, fmt.Errorf("ids: read random: %w", err)
		}
		g.lastMs = nowMs
		g.counter = (uint16(seed[0])<<8 | uint16(seed[1])) & maxCounter
	case g.counter < maxCounter:
		g.counter++
	default:
		g.lastMs++
		g.counter = 0
	}

	var u UUID
	ms := g.lastMs
	u[0] = byte(ms >> 40)
	u[1] = byte(ms >> 32)
	u[2] = byte(ms >> 24)
	u[3] = byte(ms >> 16)
	u[4] = byte(ms >> 8)
	u[5] = byte(ms)
	u[6] = 0x70 | byte(g.counter>>8)
	u[7] = byte(g.counter)
	if _, err := io.ReadFull(g.random, u[8:]); err != nil {
		return Nil, fmt.Errorf("ids: read random: %w", err)
	}
	u[8] = 0x80 | u[8]&0x3F
	return u, nil
}

func (g *Generator) MustNewV7() UUID {
	u, err := g.NewV7()
	if err != nil {
		panic(err)
	}
	return u
}

var defaultGenerator = NewGenerator(clock.System())

func NewV7() UUID { return defaultGenerator.MustNewV7() }
