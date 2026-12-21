package layout

import (
	"errors"
	"math"
)

const (
	// MinPaneWidth is the minimum allowed width (in columns) for any pane.
	MinPaneWidth = 10
	// MinPaneHeight is the minimum allowed height (in rows) for any pane.
	MinPaneHeight = 4
)

var (
	// ErrPaneNotFound is returned when a requested pane ID is not in the tree.
	ErrPaneNotFound = errors.New("layout: pane not found")
	// ErrTooSmall is returned when a split cannot satisfy minimum pane dimensions.
	ErrTooSmall = errors.New("layout: pane too small to split")
)

// Axis determines how a split node divides its area.
type Axis int

const (
	// SplitVertical places children side by side (left | right), matching tmux `%`.
	SplitVertical Axis = iota
	// SplitHorizontal places children stacked (top / bottom), matching tmux `"`.
	SplitHorizontal
)

// Direction specifies focus navigation or resize direction.
type Direction int

const (
	DirLeft Direction = iota
	DirRight
	DirUp
	DirDown
)

// Rect is an integer bounding box on the terminal grid.
type Rect struct {
	X int
	Y int
	W int
	H int
}

// PaneRect pairs a pane ID with its computed screen rectangle.
type PaneRect struct {
	PaneID int
	Rect   Rect
}

// Node is a node in the binary layout tree.
// Leaf nodes have First == nil && Second == nil and hold a PaneID.
// Split nodes have First != nil && Second != nil and divide their area using Axis and Ratio.
type Node struct {
	PaneID int
	Axis   Axis
	Ratio  float64 // fraction allocated to First (0 < Ratio < 1)
	First  *Node
	Second *Node
}

// IsLeaf reports whether n is a leaf pane node.
func (n *Node) IsLeaf() bool {
	return n.First == nil && n.Second == nil
}

// Tree manages the binary split layout, active focus, and zoom state for a window.
type Tree struct {
	Root   *Node
	Active int
	Zoomed bool
}

// NewTree creates a layout tree containing a single pane.
func NewTree(paneID int) *Tree {
	return &Tree{
		Root:   &Node{PaneID: paneID},
		Active: paneID,
	}
}

// Count returns the number of panes in the tree.
func (t *Tree) Count() int {
	if t == nil || t.Root == nil {
		return 0
	}
	return countLeaves(t.Root)
}

func countLeaves(n *Node) int {
	if n == nil {
		return 0
	}
	if n.IsLeaf() {
		return 1
	}
	return countLeaves(n.First) + countLeaves(n.Second)
}

// PaneIDs returns all pane IDs in left-to-right / top-to-bottom traversal order.
func (t *Tree) PaneIDs() []int {
	if t == nil || t.Root == nil {
		return nil
	}
	var ids []int
	collectIDs(t.Root, &ids)
	return ids
}

func collectIDs(n *Node, out *[]int) {
	if n == nil {
		return
	}
	if n.IsLeaf() {
		*out = append(*out, n.PaneID)
		return
	}
	collectIDs(n.First, out)
	collectIDs(n.Second, out)
}

// CanSplit reports whether targetID can be split along axis within area while respecting minimum pane dimensions.
func (t *Tree) CanSplit(targetID int, axis Axis, area Rect) error {
	if t == nil || t.Root == nil {
		return ErrPaneNotFound
	}
	r, ok := t.paneRect(targetID, area)
	if !ok {
		return ErrPaneNotFound
	}
	if axis == SplitVertical {
		// Need room for left + 1-cell border + right.
		if r.W < MinPaneWidth*2+1 || r.H < MinPaneHeight {
			return ErrTooSmall
		}
		return nil
	}
	// Need room for top + 1-cell border + bottom.
	if r.H < MinPaneHeight*2+1 || r.W < MinPaneWidth {
		return ErrTooSmall
	}
	return nil
}

// Split splits targetID along axis, inserting newPaneID as the second sibling and focusing it.
// Splitting clears zoom mode so the new pane is immediately visible.
func (t *Tree) Split(targetID, newPaneID int, axis Axis, area Rect) error {
	if err := t.CanSplit(targetID, axis, area); err != nil {
		return err
	}
	leaf, _ := findNodeAndParent(t.Root, targetID)
	if leaf == nil {
		return ErrPaneNotFound
	}

	oldID := leaf.PaneID
	leaf.Axis = axis
	leaf.Ratio = 0.5
	leaf.First = &Node{PaneID: oldID}
	leaf.Second = &Node{PaneID: newPaneID}
	leaf.PaneID = 0

	t.Active = newPaneID
	t.Zoomed = false
	return nil
}

// Remove deletes paneID from the tree, promoting its sibling.
// Returns the new active pane ID, or -1 if the tree is now empty.
func (t *Tree) Remove(paneID int) (int, error) {
	if t == nil || t.Root == nil {
		return -1, ErrPaneNotFound
	}

	if t.Root.IsLeaf() {
		if t.Root.PaneID != paneID {
			return -1, ErrPaneNotFound
		}
		t.Root = nil
		t.Active = -1
		t.Zoomed = false
		return -1, nil
	}

	node, parent := findNodeAndParent(t.Root, paneID)
	if node == nil {
		return t.Active, ErrPaneNotFound
	}

	var sibling *Node
	if parent.First == node {
		sibling = parent.Second
	} else {
		sibling = parent.First
	}

	// Replace parent contents in place with sibling.
	*parent = *sibling

	if t.Active == paneID {
		t.Active = firstLeafID(parent)
		t.Zoomed = false
	}
	return t.Active, nil
}

// ToggleZoom toggles fullscreen zoom on the active pane (no-op for a single pane).
func (t *Tree) ToggleZoom() bool {
	if t == nil || t.Count() <= 1 {
		t.Zoomed = false
		return false
	}
	t.Zoomed = !t.Zoomed
	return t.Zoomed
}

// Rects computes the screen rectangle for every visible pane inside area.
// When Zoomed is true, only the active pane is returned occupying all of area.
func (t *Tree) Rects(area Rect) []PaneRect {
	if t == nil || t.Root == nil || area.W <= 0 || area.H <= 0 {
		return nil
	}
	if t.Zoomed {
		return []PaneRect{{PaneID: t.Active, Rect: area}}
	}
	var out []PaneRect
	computeRects(t.Root, area, &out)
	return out
}

// LayoutRects computes the screen rectangle for every pane ignoring zoom state.
func (t *Tree) LayoutRects(area Rect) []PaneRect {
	if t == nil || t.Root == nil || area.W <= 0 || area.H <= 0 {
		return nil
	}
	var out []PaneRect
	computeRects(t.Root, area, &out)
	return out
}

func (t *Tree) paneRect(paneID int, area Rect) (Rect, bool) {
	for _, pr := range t.LayoutRects(area) {
		if pr.PaneID == paneID {
			return pr.Rect, true
		}
	}
	return Rect{}, false
}

func computeRects(n *Node, area Rect, out *[]PaneRect) {
	if n == nil {
		return
	}
	if n.IsLeaf() {
		*out = append(*out, PaneRect{PaneID: n.PaneID, Rect: area})
		return
	}

	first, second := splitArea(area, n.Axis, n.Ratio)
	computeRects(n.First, first, out)
	computeRects(n.Second, second, out)
}

func splitArea(area Rect, axis Axis, ratio float64) (Rect, Rect) {
	if ratio <= 0 || ratio >= 1 {
		ratio = 0.5
	}
	if axis == SplitVertical {
		avail := area.W - 1 // 1 column reserved for vertical border
		if avail < 2 {
			firstW := max(1, area.W/2)
			return Rect{X: area.X, Y: area.Y, W: firstW, H: area.H},
				Rect{X: area.X + firstW, Y: area.Y, W: max(0, area.W-firstW), H: area.H}
		}
		firstW := int(math.Round(float64(avail) * ratio))
		minW := min(MinPaneWidth, avail/2)
		firstW = clamp(firstW, minW, avail-minW)
		secondW := avail - firstW
		return Rect{X: area.X, Y: area.Y, W: firstW, H: area.H},
			Rect{X: area.X + firstW + 1, Y: area.Y, W: secondW, H: area.H}
	}

	avail := area.H - 1 // 1 row reserved for horizontal border
	if avail < 2 {
		firstH := max(1, area.H/2)
		return Rect{X: area.X, Y: area.Y, W: area.W, H: firstH},
			Rect{X: area.X, Y: area.Y + firstH, W: area.W, H: max(0, area.H-firstH)}
	}
	firstH := int(math.Round(float64(avail) * ratio))
	minH := min(MinPaneHeight, avail/2)
	firstH = clamp(firstH, minH, avail-minH)
	secondH := avail - firstH
	return Rect{X: area.X, Y: area.Y, W: area.W, H: firstH},
		Rect{X: area.X, Y: area.Y + firstH + 1, W: area.W, H: secondH}
}

// FocusDir moves focus from the active pane to the best neighboring pane in dir.
// Returns true if focus changed.
func (t *Tree) FocusDir(dir Direction, area Rect) bool {
	if t == nil || t.Root == nil || t.Zoomed {
		return false
	}
	rects := t.LayoutRects(area)
	if len(rects) <= 1 {
		return false
	}

	var cur Rect
	found := false
	for _, pr := range rects {
		if pr.PaneID == t.Active {
			cur = pr.Rect
			found = true
			break
		}
	}
	if !found {
		return false
	}

	curCX := cur.X + cur.W/2
	curCY := cur.Y + cur.H/2

	bestID := -1
	bestPrimary := math.MaxInt
	bestSecondary := math.MaxInt

	for _, pr := range rects {
		if pr.PaneID == t.Active {
			continue
		}
		cand := pr.Rect
		var primary, secondary int
		var ok bool

		switch dir {
		case DirLeft:
			if cand.X+cand.W <= cur.X {
				primary = cur.X - (cand.X + cand.W)
				overlap := rangeOverlap(cur.Y, cur.Y+cur.H, cand.Y, cand.Y+cand.H)
				secondary = absInt(curCY - (cand.Y + cand.H/2))
				if overlap > 0 {
					secondary = 0
				}
				ok = true
			}
		case DirRight:
			if cand.X >= cur.X+cur.W {
				primary = cand.X - (cur.X + cur.W)
				overlap := rangeOverlap(cur.Y, cur.Y+cur.H, cand.Y, cand.Y+cand.H)
				secondary = absInt(curCY - (cand.Y + cand.H/2))
				if overlap > 0 {
					secondary = 0
				}
				ok = true
			}
		case DirUp:
			if cand.Y+cand.H <= cur.Y {
				primary = cur.Y - (cand.Y + cand.H)
				overlap := rangeOverlap(cur.X, cur.X+cur.W, cand.X, cand.X+cand.W)
				secondary = absInt(curCX - (cand.X + cand.W/2))
				if overlap > 0 {
					secondary = 0
				}
				ok = true
			}
		case DirDown:
			if cand.Y >= cur.Y+cur.H {
				primary = cand.Y - (cur.Y + cur.H)
				overlap := rangeOverlap(cur.X, cur.X+cur.W, cand.X, cand.X+cand.W)
				secondary = absInt(curCX - (cand.X + cand.W/2))
				if overlap > 0 {
					secondary = 0
				}
				ok = true
			}
		}

		if !ok {
			continue
		}
		if primary < bestPrimary || (primary == bestPrimary && secondary < bestSecondary) {
			bestPrimary = primary
			bestSecondary = secondary
			bestID = pr.PaneID
		}
	}

	if bestID >= 0 {
		t.Active = bestID
		return true
	}
	return false
}

// Resize adjusts the split ratio of the nearest ancestor split affecting paneID along dir by delta cells.
// Returns true if the layout changed.
func (t *Tree) Resize(paneID int, dir Direction, delta int, area Rect) bool {
	if t == nil || t.Root == nil || t.Zoomed || delta <= 0 {
		return false
	}
	targetAxis := SplitVertical
	if dir == DirUp || dir == DirDown {
		targetAxis = SplitHorizontal
	}

	type frame struct {
		node    *Node
		area    Rect
		inFirst bool
	}

	var path []frame
	var walk func(n *Node, a Rect) bool
	walk = func(n *Node, a Rect) bool {
		if n == nil {
			return false
		}
		if n.IsLeaf() {
			return n.PaneID == paneID
		}
		r1, r2 := splitArea(a, n.Axis, n.Ratio)
		if walk(n.First, r1) {
			path = append(path, frame{node: n, area: a, inFirst: true})
			return true
		}
		if walk(n.Second, r2) {
			path = append(path, frame{node: n, area: a, inFirst: false})
			return true
		}
		return false
	}

	if !walk(t.Root, area) {
		return false
	}

	// path is ordered bottom-up (nearest ancestor first).
	for _, f := range path {
		if f.node.Axis != targetAxis {
			continue
		}
		sign := 1
		if dir == DirLeft || dir == DirUp {
			sign = -1
		}
		// Moving the divider toward left/up shrinks First and grows Second;
		// for a pane in First, "resize right/down" grows First (+delta).
		// For a pane in Second, resizing toward right/down grows Second toward right/down -> actually moves divider left/up?
		// Match tmux intuition: Ctrl+B H/J/K/L moves the pane's border in that direction:
		// - If pane is on the left/top (First), right/down grows First (+delta), left/up shrinks First (-delta).
		// - If pane is on the right/bottom (Second), right/down shrinks Second (moves divider right/down -> +delta), left/up grows Second (-delta).
		_ = f.inFirst

		avail := f.area.W - 1
		minSize := MinPaneWidth
		if targetAxis == SplitHorizontal {
			avail = f.area.H - 1
			minSize = MinPaneHeight
		}
		if avail <= minSize*2 {
			continue
		}

		curFirst := int(math.Round(float64(avail) * f.node.Ratio))
		nextFirst := clamp(curFirst+sign*delta, minSize, avail-minSize)
		if nextFirst == curFirst {
			continue
		}
		f.node.Ratio = float64(nextFirst) / float64(avail)
		return true
	}

	return false
}

// BorderMask describes which directions connect at a border cell.
type BorderMask uint8

const (
	BorderUp BorderMask = 1 << iota
	BorderDown
	BorderLeft
	BorderRight
)

// Rune returns the UTF-8 box-drawing character corresponding to m.
func (m BorderMask) Rune() rune {
	switch m {
	case BorderUp | BorderDown:
		return '│'
	case BorderLeft | BorderRight:
		return '─'
	case BorderUp | BorderDown | BorderRight:
		return '├'
	case BorderUp | BorderDown | BorderLeft:
		return '┤'
	case BorderLeft | BorderRight | BorderDown:
		return '┬'
	case BorderLeft | BorderRight | BorderUp:
		return '┴'
	case BorderUp | BorderDown | BorderLeft | BorderRight:
		return '┼'
	case BorderDown | BorderRight:
		return '┌'
	case BorderDown | BorderLeft:
		return '┐'
	case BorderUp | BorderRight:
		return '└'
	case BorderUp | BorderLeft:
		return '┘'
	case BorderUp, BorderDown:
		return '│'
	case BorderLeft, BorderRight:
		return '─'
	default:
		return ' '
	}
}

// BorderCell represents a single rendered separator cell on screen.
type BorderCell struct {
	X      int
	Y      int
	Char   rune
	Active bool
}

// Borders computes all internal separator cells with proper UTF-8 box-drawing junctions.
// Border cells touching the active pane are flagged Active=true.
func (t *Tree) Borders(area Rect) []BorderCell {
	if t == nil || t.Root == nil || t.Zoomed || t.Count() <= 1 {
		return nil
	}
	if area.W <= 0 || area.H <= 0 {
		return nil
	}

	masks := make([]BorderMask, area.W*area.H)
	activeRect, hasActive := t.paneRect(t.Active, area)

	set := func(x, y int, bit BorderMask) {
		if x < area.X || x >= area.X+area.W || y < area.Y || y >= area.Y+area.H {
			return
		}
		idx := (y-area.Y)*area.W + (x - area.X)
		masks[idx] |= bit
	}

	var walk func(n *Node, a Rect)
	walk = func(n *Node, a Rect) {
		if n == nil || n.IsLeaf() {
			return
		}
		r1, r2 := splitArea(a, n.Axis, n.Ratio)
		if n.Axis == SplitVertical {
			bx := r1.X + r1.W
			for y := a.Y; y < a.Y+a.H; y++ {
				if y > a.Y {
					set(bx, y, BorderUp)
				}
				if y < a.Y+a.H-1 {
					set(bx, y, BorderDown)
				}
				// Extend into junction lines at the top and bottom edges of this split region.
				if y == a.Y && y-1 >= area.Y {
					set(bx, y-1, BorderDown)
				}
				if y == a.Y+a.H-1 && y+1 < area.Y+area.H {
					set(bx, y+1, BorderUp)
				}
			}
			// Connect the divider ends to perpendicular separators if present.
			if a.Y-1 >= area.Y {
				set(bx, a.Y, BorderUp)
			}
			if a.Y+a.H < area.Y+area.H {
				set(bx, a.Y+a.H-1, BorderDown)
			}
		} else {
			by := r1.Y + r1.H
			for x := a.X; x < a.X+a.W; x++ {
				if x > a.X {
					set(x, by, BorderLeft)
				}
				if x < a.X+a.W-1 {
					set(x, by, BorderRight)
				}
				if x == a.X && x-1 >= area.X {
					set(x-1, by, BorderRight)
				}
				if x == a.X+a.W-1 && x+1 < area.X+area.W {
					set(x+1, by, BorderLeft)
				}
			}
			if a.X-1 >= area.X {
				set(a.X, by, BorderLeft)
			}
			if a.X+a.W < area.X+area.W {
				set(a.X+a.W-1, by, BorderRight)
			}
		}
		walk(n.First, r1)
		walk(n.Second, r2)
	}

	walk(t.Root, area)

	var cells []BorderCell
	for ry := range area.H {
		for rx := range area.W {
			m := masks[ry*area.W+rx]
			if m == 0 {
				continue
			}
			x := area.X + rx
			y := area.Y + ry
			active := hasActive && isAdjacentToRect(x, y, activeRect)
			cells = append(cells, BorderCell{
				X:      x,
				Y:      y,
				Char:   m.Rune(),
				Active: active,
			})
		}
	}
	return cells
}

func isAdjacentToRect(x, y int, r Rect) bool {
	return x >= r.X-1 && x <= r.X+r.W && y >= r.Y-1 && y <= r.Y+r.H
}

func findNodeAndParent(root *Node, paneID int) (*Node, *Node) {
	if root == nil {
		return nil, nil
	}
	if root.IsLeaf() {
		if root.PaneID == paneID {
			return root, nil
		}
		return nil, nil
	}
	if root.First.IsLeaf() && root.First.PaneID == paneID {
		return root.First, root
	}
	if root.Second.IsLeaf() && root.Second.PaneID == paneID {
		return root.Second, root
	}
	if n, p := findNodeAndParent(root.First, paneID); n != nil {
		return n, p
	}
	return findNodeAndParent(root.Second, paneID)
}

func firstLeafID(n *Node) int {
	for n != nil && !n.IsLeaf() {
		n = n.First
	}
	if n == nil {
		return -1
	}
	return n.PaneID
}

func rangeOverlap(a1, a2, b1, b2 int) int {
	start := max(a1, b1)
	end := min(a2, b2)
	if end <= start {
		return 0
	}
	return end - start
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// FindDivider returns the split node whose divider line occupies (x, y) inside area,
// along with that split node's bounding box. Returns nil if (x, y) is not on a divider.
func (t *Tree) FindDivider(x, y int, area Rect) (*Node, Rect) {
	if t == nil || t.Root == nil || t.Zoomed {
		return nil, Rect{}
	}
	return findDividerNode(t.Root, area, x, y)
}

func findDividerNode(n *Node, a Rect, x, y int) (*Node, Rect) {
	if n == nil || n.IsLeaf() {
		return nil, Rect{}
	}
	r1, r2 := splitArea(a, n.Axis, n.Ratio)
	if n.Axis == SplitVertical {
		bx := r1.X + r1.W
		if x == bx && y >= a.Y && y < a.Y+a.H {
			return n, a
		}
	} else {
		by := r1.Y + r1.H
		if y == by && x >= a.X && x < a.X+a.W {
			return n, a
		}
	}
	if hit, ha := findDividerNode(n.First, r1, x, y); hit != nil {
		return hit, ha
	}
	return findDividerNode(n.Second, r2, x, y)
}

// MoveDivider moves a split node's divider line to (x, y), clamping to MinPaneWidth/MinPaneHeight.
func (t *Tree) MoveDivider(n *Node, nodeArea Rect, x, y int) bool {
	if n == nil || n.IsLeaf() || t == nil || t.Zoomed {
		return false
	}
	if n.Axis == SplitVertical {
		avail := nodeArea.W - 1
		if avail <= MinPaneWidth*2 {
			return false
		}
		nextFirst := clamp(x-nodeArea.X, MinPaneWidth, avail-MinPaneWidth)
		nextRatio := float64(nextFirst) / float64(avail)
		if nextRatio == n.Ratio {
			return false
		}
		n.Ratio = nextRatio
		return true
	}
	avail := nodeArea.H - 1
	if avail <= MinPaneHeight*2 {
		return false
	}
	nextFirst := clamp(y-nodeArea.Y, MinPaneHeight, avail-MinPaneHeight)
	nextRatio := float64(nextFirst) / float64(avail)
	if nextRatio == n.Ratio {
		return false
	}
	n.Ratio = nextRatio
	return true
}
