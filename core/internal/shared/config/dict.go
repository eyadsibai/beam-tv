package config

// Dict is a string map that remembers the order keys were first set in, as a Python
// dict does: Beam lists TVs in the order they were added.
type Dict struct {
	keys []string
	vals map[string]string
}

// NewDict makes an empty Dict.
func NewDict() *Dict { return &Dict{vals: map[string]string{}} }

// Set sets key, keeping its place if it's already there.
func (d *Dict) Set(key, val string) {
	if _, ok := d.vals[key]; !ok {
		d.keys = append(d.keys, key)
	}
	d.vals[key] = val
}

// Delete removes key, as Python's del d[key] (nothing when it isn't there).
func (d *Dict) Delete(key string) {
	if _, ok := d.vals[key]; !ok {
		return
	}
	delete(d.vals, key)
	for i, k := range d.keys {
		if k == key {
			d.keys = append(d.keys[:i], d.keys[i+1:]...)
			break
		}
	}
}

// Get returns key's value and whether it's set.
func (d *Dict) Get(key string) (string, bool) {
	v, ok := d.vals[key]
	return v, ok
}

// Value is key's value, or "" when it isn't set.
func (d *Dict) Value(key string) string { return d.vals[key] }

// Has reports whether key is set.
func (d *Dict) Has(key string) bool {
	_, ok := d.vals[key]
	return ok
}

// Keys are the keys in order.
func (d *Dict) Keys() []string { return append([]string(nil), d.keys...) }

// Len is the number of keys.
func (d *Dict) Len() int { return len(d.keys) }

// Update is Python's d |= other: other's values win, new keys go at the end.
func (d *Dict) Update(other *Dict) {
	for _, k := range other.keys {
		d.Set(k, other.vals[k])
	}
}

// Copy returns a new Dict with the same keys in the same order.
func (d *Dict) Copy() *Dict {
	out := NewDict()
	out.Update(d)
	return out
}
