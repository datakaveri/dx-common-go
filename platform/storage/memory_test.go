package storage_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/datakaveri/dx-common-go/platform/storage"
	"github.com/datakaveri/dx-common-go/platform/storage/storagetest"
)

func TestMemoryConformance(t *testing.T) {
	storagetest.Run(t, func(*testing.T) storage.Store { return storage.NewMemory() })
}

func TestMemoryCannotPresign(t *testing.T) {
	m := storage.NewMemory()
	if _, err := m.PresignGet(context.Background(), "k", time.Minute); !errors.Is(err, storage.ErrUnsupported) {
		t.Errorf("PresignGet err = %v, want ErrUnsupported", err)
	}
}
