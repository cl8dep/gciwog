package store

import (
	"context"
	"fmt"
	"reflect"
	"time"

	"gorm.io/gorm/schema"
)

func init() { schema.RegisterSerializer("ms", msSerializer{}) }

// msSerializer stores a time.Time as Unix milliseconds and the zero time as 0,
// which keeps "finished > 0" queries simple on every database.
type msSerializer struct{}

func (msSerializer) Scan(ctx context.Context, field *schema.Field, dst reflect.Value, dbValue any) error {
	var v int64
	switch x := dbValue.(type) {
	case nil:
	case int64:
		v = x
	case int32:
		v = int64(x)
	default:
		return fmt.Errorf("ms serializer: unexpected %T", dbValue)
	}
	t := time.Time{}
	if v != 0 {
		t = time.UnixMilli(v)
	}
	return field.Set(ctx, dst, t)
}

func (msSerializer) Value(_ context.Context, _ *schema.Field, _ reflect.Value, fieldValue any) (any, error) {
	t, _ := fieldValue.(time.Time)
	if t.IsZero() {
		return int64(0), nil
	}
	return t.UnixMilli(), nil
}
