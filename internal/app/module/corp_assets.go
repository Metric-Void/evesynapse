package module

// CorpAssetBrowser is the location tree and the selected node's direct contents.
type CorpAssetBrowser struct {
	Locations []*CorpAssetNode
	Selected  *CorpAssetNode
	Contents  []CorpAssetRow
	Previous  string
	Next      string
	Page      int
	Pages     int
}

type CorpAssetNode struct {
	Title, Href string
	Place       PlaceRef
	Children    []*CorpAssetNode
	Parent      *CorpAssetNode
	Stacks      int
	Location    bool
	Open        bool
	Selected    bool
}

type CorpAssetRow struct {
	Name, TypeName, Quantity, Note, ContentsHref string
	TypeID                                       int64
}
