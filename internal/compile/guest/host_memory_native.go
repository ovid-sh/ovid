//go:build !wasip1

package guest

func regionBytes(m mapping, p int64, writing bool) []byte {
	return m.data[p-m.base : m.size : m.size]
}
