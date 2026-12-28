package templates

// EditView is the data for the .hurl text editor page.
type EditView struct {
	Service string
	Path    string
	Name    string
	Content string // raw .hurl text (seed for the <textarea>)
	Hash    string // names Content; a save tells by it whether the file is still that
}
