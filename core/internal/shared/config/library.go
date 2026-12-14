package config

// LibraryPrefix starts the setting of a media library: BEAM_LIBRARY_<name>="<kind> <url> ..."
const LibraryPrefix = "BEAM_LIBRARY_"

// IsName says whether s can name a TV, a speaker or a library: lowercase letters, digits and _.
func IsName(s string) bool { return isName(s) }

// LibraryEditable is nil, or a ReadOnlyConfig when a library's line is one Beam can't change.
func LibraryEditable(name string) error { return requireEditable(LibraryPrefix + name) }

// SaveLibrary saves a library's line; where is the file it's in.
func SaveLibrary(name, value string) (where string, err error) {
	err = changeSettings(func(c *change) error {
		where = target()
		return c.save(LibraryPrefix+name, value)
	})
	return where, err
}

// DropLibrary removes a library's line, from the learned file too: one saved there while the
// config was read-only would come back.
func DropLibrary(name string) error {
	return changeSettings(func(c *change) error { return c.remove(LibraryPrefix+name, "") })
}
