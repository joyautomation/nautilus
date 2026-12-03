package ir

// CopyInto makes dst a deep copy of src, reusing dst's storage: what
// CloneValue makes, without allocating once dst has the same shape as
// src (the same block, every array and structure the same length, every
// nested instance present). Where a part's shape differs, that part is
// cloned. STRING slots share their bytes, as Go strings are immutable.
//
// dst must be storage its owner allocated and shares with no one (a
// CloneValue, NewFBInstance or an earlier CopyInto): its arrays and
// structures are written element by element. Nothing of src is kept in
// dst, so src may change afterwards. A block's execution frame and in-out
// record (StepFrame) stay dst's own.
//
// It reports false, copying nothing, when dst is not an instance of src's
// block laid out alike (another FBDef, another slot count): the caller
// clones instead.
func CopyInto(dst, src *FBInstance) bool {
	if dst == nil || src == nil || dst.Def != src.Def || len(dst.Slots) != len(src.Slots) {
		return false
	}
	for i := range src.Slots {
		copyValueInto(&dst.Slots[i], &src.Slots[i])
	}
	return true
}

// copyValueInto makes *dst a deep copy of *src, reusing dst's arrays,
// structures and instances where their shape matches.
func copyValueInto(dst, src *Value) {
	switch src.Kind {
	case TypeFB:
		if src.FB != nil && dst.Kind == TypeFB && dst.FB != nil && dst.FB != src.FB && CopyInto(dst.FB, src.FB) {
			fb := dst.FB
			*dst = *src
			dst.FB = fb
			return
		}
	case TypeArray:
		if src.Arr != nil && dst.Kind == TypeArray && len(dst.Arr) == len(src.Arr) && !sameBacking(dst.Arr, src.Arr) {
			arr := dst.Arr
			*dst = *src
			dst.Arr = arr
			for i := range src.Arr {
				copyValueInto(&arr[i], &src.Arr[i])
			}
			return
		}
	case TypeStruct:
		if src.Fld != nil && dst.Kind == TypeStruct && len(dst.Fld) == len(src.Fld) && !sameBacking(dst.Fld, src.Fld) {
			fld := dst.Fld
			*dst = *src
			dst.Fld = fld
			for i := range src.Fld {
				copyValueInto(&fld[i], &src.Fld[i])
			}
			return
		}
	default:
		*dst = *src
		return
	}
	*dst = CloneValue(*src)
}

// sameBacking reports whether two non-empty slices start at the same
// element: dst already IS src there, so it is cloned, never written
// element by element over the source.
func sameBacking(a, b []Value) bool {
	return len(a) > 0 && len(b) > 0 && &a[0] == &b[0]
}
