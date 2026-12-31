package objectstore_test

import (
	"context"
	"errors"
	"testing"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/objectstore"
)

// eager is a store that makes a missing bucket when something is written to it, as SeaweedFS does.
type eager struct {
	objectstore.Store
	made bool
}

var errNoBucket = errors.New("there is no such bucket")

func (e *eager) Put(context.Context, string, []byte) error {
	e.made = true
	return nil
}

func (e *eager) List(context.Context, string) ([]objectstore.Object, error) {
	if !e.made {
		return nil, errNoBucket
	}
	return nil, nil
}

func TestAMissingBucketIsNotMade(t *testing.T) {
	store := &eager{}
	if err := objectstore.Test(t.Context(), store, v1alpha1.ObjectStoreSpec{}); !errors.Is(err, errNoBucket) || store.made {
		t.Errorf("got %v, and the bucket was made: %v", err, store.made)
	}
}
