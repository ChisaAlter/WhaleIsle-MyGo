package session

import "slices"

func cloneSessionOrders(in map[string][]string) map[string][]string {
	out := map[string][]string{}
	for k, v := range in {
		out[k] = slices.Clone(v)
	}
	return out
}

func (s *Store) InsertLocalSessionBefore(generation uint64, key, id, before string) {
	if key != "::flat" && key != "::scratch" {
		return
	}
	s.InsertSessionBeforeForHost(generation, key, id, before)
}
