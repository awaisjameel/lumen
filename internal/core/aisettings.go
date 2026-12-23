package core

// How alike two groups of faces must be to count as one person, from
// FaceMatchMin (joins more, with more mix-ups) to FaceMatchMax (joins less,
// and may show one person twice). frontend/src/bridge mirrors them.
const (
	FaceMatchDefault = 65
	FaceMatchMin     = 0
	FaceMatchMax     = 100
)

// FaceClarity is how clear a face must be to start someone new. Any face may
// still join a person it is like.
type FaceClarity string

// The clarities, from the most faces to the fewest.
const (
	FaceClarityRelaxed  FaceClarity = "relaxed"
	FaceClarityBalanced FaceClarity = "balanced"
	FaceClarityStrict   FaceClarity = "strict"
)

// FaceClarities returns the clarities, the least demanding first.
func FaceClarities() []FaceClarity {
	return []FaceClarity{FaceClarityRelaxed, FaceClarityBalanced, FaceClarityStrict}
}

// FaceGrouping is what the user decides about how faces become people.
type FaceGrouping struct {
	Match     int // FaceMatchMin..FaceMatchMax
	Clarity   FaceClarity
	MinPhotos int // PersonMinPhotosMin..PersonMinPhotosMax
}

// SearchBreadth is how far from the best match a search by meaning goes on.
type SearchBreadth string

// The breadths, from the fewest results to the most.
const (
	SearchClosest  SearchBreadth = "closest"
	SearchBalanced SearchBreadth = "balanced"
	SearchBroad    SearchBreadth = "broad"
)

// SearchBreadths returns the breadths, the narrowest first.
func SearchBreadths() []SearchBreadth {
	return []SearchBreadth{SearchClosest, SearchBalanced, SearchBroad}
}
