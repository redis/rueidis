package om

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"unsafe"

	"github.com/redis/rueidis"
)

func newHashConvFactory(t reflect.Type, schema schema) *hashConvFactory {
	factory := &hashConvFactory{fields: make(map[string]fieldConv, len(schema.fields))}
	for name, f := range schema.fields {
		conv, ok := converters.val[f.typ.Kind()]
		switch f.typ.Kind() {
		case reflect.Ptr:
			conv, ok = converters.ptr[f.typ.Elem().Kind()]
		case reflect.Slice:
			conv, ok = converters.slice[f.typ.Elem().Kind()]
		}
		if !ok {
			k := f.typ.Kind()
			panic(fmt.Sprintf("schema %q should not contain unsupported field type %s.", t, k))
		}
		factory.fields[name] = fieldConv{conv: conv, idx: f.idx}
	}
	return factory
}

type hashConvFactory struct {
	fields map[string]fieldConv
}

type fieldConv struct {
	conv converter
	idx  int
}

func (f hashConvFactory) NewConverter(entity reflect.Value) hashConv {
	return hashConv{factory: f, entity: entity}
}

type hashConv struct {
	factory hashConvFactory
	entity  reflect.Value
}

func (r hashConv) ToHash() (fields map[string]string) {
	fields = make(map[string]string, len(r.factory.fields))
	for k, f := range r.factory.fields {
		if v, ok := r.fieldString(f); ok {
			fields[k] = v
		}
	}
	return fields
}

func (r hashConv) fieldString(f fieldConv) (string, bool) {
	ref := r.entity.Field(f.idx)
	if f.conv.ValueToString == nil {
		bs, err := json.Marshal(ref.Interface())
		return rueidis.BinaryString(bs), err == nil
	}
	return f.conv.ValueToString(ref)
}

func (r hashConv) FromHash(fields map[string]string) error {
	for k, f := range r.factory.fields {
		v, ok := fields[k]
		if !ok {
			continue
		}
		if f.conv.SetString == nil {
			if err := json.Unmarshal(unsafe.Slice(unsafe.StringData(v), len(v)), r.entity.Field(f.idx).Addr().Interface()); err != nil {
				return err
			}
		} else if err := f.conv.SetString(r.entity.Field(f.idx), v); err != nil {
			return err
		}
	}
	return nil
}

type converter struct {
	ValueToString func(value reflect.Value) (string, bool)
	SetString     func(dst reflect.Value, value string) error
}

var converters = struct {
	val   map[reflect.Kind]converter
	ptr   map[reflect.Kind]converter
	slice map[reflect.Kind]converter
}{
	ptr: map[reflect.Kind]converter{
		reflect.Int64: {
			ValueToString: func(value reflect.Value) (string, bool) {
				if value.IsNil() {
					return "", false
				}
				return strconv.FormatInt(value.Elem().Int(), 10), true
			},
			SetString: func(dst reflect.Value, value string) error {
				v, err := strconv.ParseInt(value, 10, 64)
				if err != nil {
					return err
				}
				dst.Set(reflect.ValueOf(&v))
				return nil
			},
		},
		reflect.String: {
			ValueToString: func(value reflect.Value) (string, bool) {
				if value.IsNil() {
					return "", false
				}
				return value.Elem().String(), true
			},
			SetString: func(dst reflect.Value, value string) error {
				dst.Set(reflect.ValueOf(&value))
				return nil
			},
		},
		reflect.Bool: {
			ValueToString: func(value reflect.Value) (string, bool) {
				if value.IsNil() {
					return "", false
				}
				if value.Elem().Bool() {
					return "t", true
				}
				return "f", true
			},
			SetString: func(dst reflect.Value, value string) error {
				b := value == "t"
				dst.Set(reflect.ValueOf(&b))
				return nil
			},
		},
		reflect.Struct: {
			ValueToString: nil,
			SetString:     nil,
		},
	},
	val: map[reflect.Kind]converter{
		reflect.Int64: {
			ValueToString: func(value reflect.Value) (string, bool) {
				return strconv.FormatInt(value.Int(), 10), true
			},
			SetString: func(dst reflect.Value, value string) error {
				v, err := strconv.ParseInt(value, 10, 64)
				if err != nil {
					return err
				}
				dst.SetInt(v)
				return nil
			},
		},
		reflect.String: {
			ValueToString: func(value reflect.Value) (string, bool) {
				return value.String(), true
			},
			SetString: func(dst reflect.Value, value string) error {
				dst.SetString(value)
				return nil
			},
		},
		reflect.Bool: {
			ValueToString: func(value reflect.Value) (string, bool) {
				if value.Bool() {
					return "t", true
				}
				return "f", true
			},
			SetString: func(dst reflect.Value, value string) error {
				dst.SetBool(value == "t")
				return nil
			},
		},
		reflect.Struct: {
			ValueToString: nil,
			SetString:     nil,
		},
	},
	slice: map[reflect.Kind]converter{
		reflect.Uint8: {
			ValueToString: func(value reflect.Value) (string, bool) {
				return rueidis.BinaryString(value.Bytes()), true
			},
			SetString: func(dst reflect.Value, value string) error {
				dst.SetBytes(unsafe.Slice(unsafe.StringData(value), len(value)))
				return nil
			},
		},
		reflect.Float32: {
			ValueToString: func(value reflect.Value) (string, bool) {
				vs, ok := value.Interface().([]float32)
				return rueidis.VectorString32(vs), ok
			},
			SetString: func(dst reflect.Value, value string) error {
				dst.Set(reflect.ValueOf(rueidis.ToVector32(value)))
				return nil
			},
		},
		reflect.Float64: {
			ValueToString: func(value reflect.Value) (string, bool) {
				vs, ok := value.Interface().([]float64)
				return rueidis.VectorString64(vs), ok
			},
			SetString: func(dst reflect.Value, value string) error {
				dst.Set(reflect.ValueOf(rueidis.ToVector64(value)))
				return nil
			},
		},
		reflect.Struct: {
			ValueToString: nil,
			SetString:     nil,
		},
	},
}
