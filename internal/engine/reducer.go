package engine

import (
	"maps"
	"slices"
)

// 리듀서 도우미들. 모두 "합친 새 값"을 돌려주고 cur 와 upd 는 바꾸지 않는다.

// Append 는 두 슬라이스를 이어 붙인다. (파이썬 operator.add 에 해당)
func Append[T any](cur, upd []T) []T {
	return append(slices.Clone(cur), upd...)
}

// MergeMaps 는 cur 의 복사본에 upd 의 키를 덮어써서 돌려준다.
func MergeMaps[K comparable, V any](cur, upd map[K]V) map[K]V {
	if cur == nil && upd == nil {
		return nil
	}
	out := maps.Clone(cur)
	if out == nil {
		out = make(map[K]V, len(upd))
	}
	maps.Copy(out, upd)
	return out
}

// ReplaceNonZero 는 upd 가 제로 값(0, "", false)이 아니면 upd 로 바꿔주고, 제로 값이면 cur 를 유지한다.
func ReplaceNonZero[T comparable](cur, upd T) T {
	var zero T
	if upd == zero {
		return cur
	}
	return upd
}

// ReplaceNonEmpty 는 upd 가 비어 있지 않으면 upd 로 바꾸고, 비어 있으면 cur 를 유지한다.
func ReplaceNonEmpty[T any](cur, upd []T) []T {
	if len(upd) == 0 {
		return cur
	}
	return upd
}
