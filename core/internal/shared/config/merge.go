package config

// Merging what the tools learned with the config, which wins.

// merged is the learned file's settings under the config's.
func merged(learned, conf *Dict) *Dict {
	out := learned.Copy()
	out.Update(conf)
	for _, key := range learned.Keys() {
		if conf.Has(key) && IsTVKey(key) {
			out.SetRecord(key, MergeTV(learned.Record(key), conf.Record(key)))
		}
	}
	return out
}

// linkFields are speaker= and sonos=: one setting, the TV's speaker, spelled for its kind.
var linkFields = []string{"speaker", "sonos"}

// MergeTV is a TV's fields from the learned file, overridden by the config's field by
// field; but an explicit link (including an empty link) in the config replaces the learned one, whichever
// way either is written.
func MergeTV(learned, conf *Dict) *Dict {
	out := learned.Copy()
	for _, k := range linkFields {
		if conf.Has(k) {
			for _, l := range linkFields {
				out.Delete(l)
			}
			break
		}
	}
	out.Update(conf)
	return out
}
