package merge

type snapshot struct {
	text    string
	changes []Change
}

func (d *Draft) snapshot() snapshot {
	return snapshot{text: d.Text, changes: d.Changes}
}

func (d *Draft) record() {
	d.redo = nil
	d.undo = append(d.undo, d.snapshot())
	const (
		maxEntries = 100
		maxBytes   = 32 << 20
	)
	size := 0
	cut := len(d.undo) - 1
	for cut > 0 && len(d.undo)-cut < maxEntries {
		size += len(d.undo[cut].text) + 96*len(d.undo[cut].changes)
		if size > maxBytes {
			break
		}
		cut--
	}
	clear(d.undo[:cut])
	d.undo = d.undo[cut:]
}

func (d *Draft) Undo() bool { return d.restore(&d.undo, &d.redo) }

func (d *Draft) Redo() bool { return d.restore(&d.redo, &d.undo) }

func (d *Draft) restore(from, to *[]snapshot) bool {
	if len(*from) == 0 {
		return false
	}
	i := len(*from) - 1
	before := (*from)[i]
	(*from)[i] = snapshot{}
	*from = (*from)[:i]
	*to = append(*to, d.snapshot())
	d.Text, d.Changes = before.text, before.changes
	return true
}
