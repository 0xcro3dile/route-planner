package osm

// Counts describes the content of a map file. The sums show whether the content is right too.
type Counts struct {
	Nodes, Ways, Relations   int64
	Tags, TagBytes           int64
	Refs, Members            int64
	IDSum, RefSum, MemberSum int64
	LatSum, LonSum           int64
}

func Count(f *File) (Counts, error) {
	var total Counts
	err := Scan(f, Nodes|Ways|Relations, countBlock, func(c Counts) {
		total.Nodes += c.Nodes
		total.Ways += c.Ways
		total.Relations += c.Relations
		total.Tags += c.Tags
		total.TagBytes += c.TagBytes
		total.Refs += c.Refs
		total.Members += c.Members
		total.IDSum += c.IDSum
		total.RefSum += c.RefSum
		total.MemberSum += c.MemberSum
		total.LatSum += c.LatSum
		total.LonSum += c.LonSum
	})
	return total, err
}

func countBlock(b *Block) Counts {
	c := Counts{Nodes: int64(len(b.Nodes)), Ways: int64(len(b.Ways)), Relations: int64(len(b.Relations))}
	object := func(id int64, tags Tags) {
		c.IDSum += id
		c.Tags += int64(tags.Len())
		for i := 0; i < tags.Len(); i++ {
			key, value := tags.At(i)
			c.TagBytes += int64(len(key) + len(value))
		}
	}
	for _, n := range b.Nodes {
		object(n.ID, n.Tags)
		c.LatSum += int64(n.Lat)
		c.LonSum += int64(n.Lon)
	}
	for _, w := range b.Ways {
		object(w.ID, w.Tags)
		c.Refs += int64(len(w.Refs))
		for _, ref := range w.Refs {
			c.RefSum += ref
		}
	}
	for _, r := range b.Relations {
		object(r.ID, r.Tags)
		c.Members += int64(len(r.Members))
		for _, m := range r.Members {
			c.MemberSum += m.ID
		}
	}
	return c
}
