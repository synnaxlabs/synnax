package gorp

import (
	"reflect"
	"unsafe"

	"github.com/synnaxlabs/x/encoding"
)

// decodeEntry decodes b into e. For a pointer entry type it decodes into a new value,
// so an entry already handed out is never overwritten.
func decodeEntry[E any](dec encoding.Decoder, b []byte, e *E) error {
	t := reflect.TypeFor[E]()
	if t.Kind() != reflect.Pointer {
		return dec.Decode(b, e)
	}
	v := reflect.New(t.Elem()).Interface()
	if err := dec.Decode(b, v); err != nil {
		return err
	}
	*e = v.(E)
	return nil
}

// slab hands out pointers to zeroed values of the element type of the pointer type E
// from chunks, so a scan makes one allocation per chunk instead of one per entry.
type slab[E any] struct {
	buf  unsafe.Pointer
	left int
}

const slabSize = 32

func (s *slab[E]) next() E {
	elem := reflect.TypeFor[E]().Elem()
	if s.left == 0 {
		s.buf = reflect.MakeSlice(reflect.SliceOf(elem), slabSize, slabSize).UnsafePointer()
		s.left = slabSize
	}
	p := s.buf
	s.buf = unsafe.Add(p, elem.Size())
	s.left--
	return *(*E)(unsafe.Pointer(&p))
}

func decodeEntrySlab[E any](dec encoding.Decoder, b []byte, e *E, s *slab[E]) error {
	if reflect.TypeFor[E]().Kind() != reflect.Pointer {
		return dec.Decode(b, e)
	}
	v := s.next()
	if err := dec.Decode(b, any(v)); err != nil {
		return err
	}
	*e = v
	return nil
}
