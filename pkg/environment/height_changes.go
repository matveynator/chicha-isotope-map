package environment

// HeightRange summarizes a set of elevations without retaining individual samples.
type HeightRange struct {
	Count    int
	Min, Max float64
}

func (heights *HeightRange) add(other HeightRange) {
	if other.Count == 0 {
		return
	}
	if heights.Count == 0 {
		*heights = other
		return
	}
	heights.Count += other.Count
	heights.Min = min(heights.Min, other.Min)
	heights.Max = max(heights.Max, other.Max)
}

func (heights *HeightRange) observe(height float64) {
	heights.add(HeightRange{Count: 1, Min: height, Max: height})
}

type HeightChanges struct {
	Added, Previous, Corrected, Removed HeightRange
	Unchanged, Missing                  int
}

func (changes *HeightChanges) Observe(previous, current *float64) {
	hadHeight := previous != nil && finiteAltitude(*previous)
	hasHeight := current != nil && finiteAltitude(*current)
	switch {
	case !hasHeight && hadHeight:
		changes.Removed.observe(*previous)
	case !hasHeight:
		changes.Missing++
	case !hadHeight:
		changes.Added.observe(*current)
	case *previous == *current:
		changes.Unchanged++
	default:
		changes.Previous.observe(*previous)
		changes.Corrected.observe(*current)
	}
}

func (changes *HeightChanges) Merge(other HeightChanges) {
	changes.Added.add(other.Added)
	changes.Previous.add(other.Previous)
	changes.Corrected.add(other.Corrected)
	changes.Removed.add(other.Removed)
	changes.Unchanged += other.Unchanged
	changes.Missing += other.Missing
}
