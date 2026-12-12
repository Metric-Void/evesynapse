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
	// Search is the item-name query in force; Searching is true when it
	// is non-empty. OverviewHref keeps the query but drops the pick,
	// ClearHref drops both.
	Search       string
	Searching    bool
	Regex        bool
	RegexError   string
	MatchStacks  int
	OverviewHref string
	ClearHref    string
}

type CorpAssetNode struct {
	Title, Href string
	Place       PlaceRef
	Children    []*CorpAssetNode
	Parent      *CorpAssetNode
	Stacks      int
	Hit         int // matching stacks in this subtree while searching
	Location    bool
	SecKnown    bool
	SecText     string
	SecTier     int
	Open        bool
	Selected    bool
}

type CorpAssetRow struct {
	Name, TypeName, Quantity, Note, ContentsHref string
	TypeID                                       int64
}
