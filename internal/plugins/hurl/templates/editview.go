package templates

// EditView is the data for the .hurl text editor page.
type EditView struct {
	Service string
	Path    string
	Name    string
	Content string // raw .hurl text (seed for the <textarea>)
}
