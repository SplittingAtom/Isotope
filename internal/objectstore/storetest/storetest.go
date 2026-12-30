// Package storetest is an object store in memory, for tests.
package storetest

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/objectstore"
)

// Memory is one store, whatever address it is opened with. It accepts the keys "good" and
// "good", and finds the bucket "gone" missing.
type Memory struct {
	mu      sync.Mutex
	objects map[string][]byte
}

// Open is an objectstore.Opener.
func (m *Memory) Open(spec v1alpha1.ObjectStoreSpec, keys objectstore.Keys) objectstore.Store {
	v := &view{Memory: m}
	switch {
	case keys != objectstore.Keys{AccessKeyID: "good", SecretAccessKey: "good"}:
		v.err = errors.New("the store does not accept these keys")
	case spec.Bucket == "gone":
		v.err = errors.New("the store has no such bucket")
	}
	return v
}

type view struct {
	*Memory
	err error
}

func (v *view) Put(_ context.Context, key string, content []byte) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.err != nil {
		return v.err
	}
	if v.objects == nil {
		v.objects = map[string][]byte{}
	}
	v.objects[key] = slices.Clone(content)
	return nil
}

func (v *view) Get(_ context.Context, key string) ([]byte, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	content, ok := v.objects[key]
	if v.err == nil && !ok {
		return nil, objectstore.ErrNotFound
	}
	return content, v.err
}

func (v *view) Delete(_ context.Context, key string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.objects, key)
	return v.err
}

func (v *view) List(_ context.Context, prefix string) ([]objectstore.Object, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	var out []objectstore.Object
	for key, content := range v.objects {
		if strings.HasPrefix(key, prefix) {
			out = append(out, objectstore.Object{Key: key, Size: int64(len(content)), Modified: time.Now()})
		}
	}
	slices.SortFunc(out, func(a, b objectstore.Object) int { return strings.Compare(a.Key, b.Key) })
	return out, v.err
}

func (v *view) Folders(ctx context.Context, prefix string) ([]string, error) {
	objects, err := v.List(ctx, prefix)
	var out []string
	for _, o := range objects {
		if name, _, below := strings.Cut(strings.TrimPrefix(o.Key, prefix), "/"); below && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out, err
}
