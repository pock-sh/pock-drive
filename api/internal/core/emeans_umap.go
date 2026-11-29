package core

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

type ClusterMapIn struct {
	Folder *uuid.UUID
	Tag    string
	Space  string
	K      int
}

type ClusterTopic struct {
	ID       int      `json:"id"`
	Label    string   `json:"label"`
	Count    int      `json:"count"`
	CX       float64  `json:"cx"`
	CY       float64  `json:"cy"`
	TopTerms []string `json:"top_terms"`
}

type ClusterPoint struct {
	ID           uuid.UUID `json:"id"`
	ParentID     uuid.UUID `json:"parent_id"`
	Name         string    `json:"name"`
	DisplayTitle string    `json:"display_title"`
	Location     string    `json:"location"`
	Mime         string    `json:"mime"`
	Size         int64     `json:"size"`
	Snippet      string    `json:"snippet"`
	X            float64   `json:"x"`
	Y            float64   `json:"y"`
	Cluster      int       `json:"cluster"`
	Tags         []string  `json:"tags"`
}

type ClusterMapOut struct {
	Algorithm       string         `json:"algorithm"`
	Projection      string         `json:"projection"`
	Space           string         `json:"space"`
	AvailableSpaces []string       `json:"available_spaces"`
	Model           string         `json:"model"`
	ScopeLabel      string         `json:"scope_label"`
	TotalDocs       int            `json:"total_docs"`
	K          int            `json:"k"`
	Epochs     float64        `json:"epochs"`
	ElapsedMs  int64          `json:"elapsed_ms"`
	Clusters   []ClusterTopic `json:"clusters"`
	Points     []ClusterPoint `json:"points"`
}

type clusterMapCacheEntry struct {
	key string
	n   int
	out *ClusterMapOut
}

var clusterMapCacheMu sync.RWMutex
var clusterMapCache = map[string]clusterMapCacheEntry{}

func (s *Service) ClusterMap(ctx context.Context, a Actor, in ClusterMapIn) (*ClusterMapOut, error) {
	start := time.Now()
	if s.hostMounts == nil || s.DB == nil || !s.DB.IsSQLite() {
		return &ClusterMapOut{
			Algorithm:  "e-means",
			Projection: "UMAP-2D",
			Model:      "google/embeddinggemma-2",
			ScopeLabel: "Drive",
			Clusters:   []ClusterTopic{},
			Points:     []ClusterPoint{},
		}, nil
	}

	allowedMounts := map[string]*hostMount{}
	startPrefix := ""
	scopeLabel := "Entire Drive"

	if in.Folder != nil {
		if m, rel, ok := s.resolveHostNode(ctx, *in.Folder); ok {
			if _, err := s.hostAnchorAccess(ctx, a, m); err != nil {
				return nil, err
			}
			allowedMounts[m.Name] = m
			startPrefix = rel
			if rel == "" {
				scopeLabel = m.Name
			} else {
				scopeLabel = path.Base(rel)
			}
		} else {
			s.hostMounts.mu.RLock()
			mounts := append([]*hostMount(nil), s.hostMounts.order...)
			s.hostMounts.mu.RUnlock()
			for _, m := range mounts {
				if _, err := s.hostAnchorAccess(ctx, a, m); err == nil {
					allowedMounts[m.Name] = m
				}
			}
		}
	} else {
		s.hostMounts.mu.RLock()
		mounts := append([]*hostMount(nil), s.hostMounts.order...)
		s.hostMounts.mu.RUnlock()
		for _, m := range mounts {
			if _, err := s.hostAnchorAccess(ctx, a, m); err == nil {
				allowedMounts[m.Name] = m
			}
		}
	}

	tagFilter := strings.TrimSpace(strings.ToLower(strings.TrimPrefix(in.Tag, "#")))
	if tagFilter != "" {
		if scopeLabel == "Entire Drive" {
			scopeLabel = "#" + tagFilter
		} else {
			scopeLabel = scopeLabel + " · #" + tagFilter
		}
	}

	space := strings.TrimSpace(strings.ToLower(in.Space))
	if space != "visual_clip" && space != "text_semantic" {
		space = "text_semantic"
	}
	allTags := s.loadAllHostTags(ctx)

	type docItem struct {
		emb  *nodeVecMemItem
		m    *hostMount
		tags []string
	}
	filterSpace := func(sp string) []docItem {
		pool := s.getNodeVecCache(ctx, sp)
		var out []docItem
		seenFolderBest := map[string]int{}
		for idx := range pool {
			er := &pool[idx]
			m, ok := allowedMounts[er.mount]
			if !ok {
				continue
			}
			if startPrefix != "" && er.rel != startPrefix && !strings.HasPrefix(er.rel, startPrefix+"/") {
				continue
			}
			eff := hostEffectiveTagsFromMap(m, er.rel, allTags[er.mount])
			tagStrs := make([]string, 0, len(eff))
			hasTag := tagFilter == ""
			for _, t := range eff {
				tagStrs = append(tagStrs, t.Tag)
				if strings.EqualFold(t.Tag, tagFilter) || strings.EqualFold(t.Name, tagFilter) {
					hasTag = true
				}
			}
			if !hasTag {
				continue
			}
			parentRel := path.Dir(er.rel)
			if parentRel == "." {
				parentRel = ""
			}
			if parentRel != "" && isGenericDocName(er.name) {
				fk := er.mount + "|" + parentRel
				if strings.EqualFold(er.name, "metadata.md") {
					if _, exists := seenFolderBest[fk]; exists {
						continue
					}
					seenFolderBest[fk] = len(out)
				} else {
					if prevIdx, exists := seenFolderBest[fk]; exists && strings.EqualFold(out[prevIdx].emb.name, "metadata.md") {
						out[prevIdx] = docItem{emb: er, m: m, tags: tagStrs}
						continue
					}
					seenFolderBest[fk] = len(out)
				}
			}
			out = append(out, docItem{emb: er, m: m, tags: tagStrs})
		}
		return out
	}

	textDocs := filterSpace("text_semantic")
	visDocs := filterSpace("visual_clip")
	availSpaces := []string{}
	if len(textDocs) > 0 {
		availSpaces = append(availSpaces, "text_semantic")
	}
	if len(visDocs) > 0 {
		availSpaces = append(availSpaces, "visual_clip")
	}

	docs := textDocs
	if space == "visual_clip" {
		docs = visDocs
	}
	if len(docs) == 0 && len(visDocs) > 0 {
		space = "visual_clip"
		docs = visDocs
	} else if len(docs) == 0 && len(textDocs) > 0 {
		space = "text_semantic"
		docs = textDocs
	}

	modelName := "google/embeddinggemma-2"
	if space == "visual_clip" {
		modelName = "google/siglip2-base-patch16-256"
	}
	totalInScope := len(docs)

	if len(docs) > 420 {
		step := float64(len(docs)) / 420.0
		sampled := make([]docItem, 0, 420)
		for i := 0; i < 420; i++ {
			idx := int(float64(i) * step)
			if idx < len(docs) {
				sampled = append(sampled, docs[idx])
			}
		}
		docs = sampled
	}
	n := len(docs)
	if n == 0 {
		return &ClusterMapOut{
			Algorithm:       "e-means",
			Projection:      "UMAP-2D",
			Space:           space,
			AvailableSpaces: availSpaces,
			Model:           modelName,
			ScopeLabel:      scopeLabel,
			TotalDocs:       0,
			K:               0,
			ElapsedMs:       time.Since(start).Milliseconds(),
			Clusters:        []ClusterTopic{},
			Points:          []ClusterPoint{},
		}, nil
	}

	k := in.K
	if k <= 0 {
		k = int(math.Round(math.Sqrt(float64(n) / 5.0)))
		if k < 3 {
			k = 3
		}
		if k > 10 {
			k = 10
		}
	}
	if k > n {
		k = n
	}

	cacheKey := fmt.Sprintf("%s|%s|%s|%d|%d|%d", scopeLabel, startPrefix, space, k, n, totalInScope)
	clusterMapCacheMu.RLock()
	if ce, ok := clusterMapCache[cacheKey]; ok && ce.n == n {
		clusterMapCacheMu.RUnlock()
		return ce.out, nil
	}
	clusterMapCacheMu.RUnlock()

	vecs := make([][]float32, n)
	for i, d := range docs {
		vecs[i] = d.emb.vec
	}

	// Mean-center + re-normalize to remove narrow-cone anisotropy so e-means & UMAP separate thematic sub-clusters cleanly!
	centered := centerAndNormalizeVecs(vecs)
	assign, epochs := runEMeansSpherical(centered, k)
	coords := projectUMAP2D(centered)

	points := make([]ClusterPoint, n)
	regRels := map[string][]string{}
	clusterDocs := make([][]int, k)
	for i, d := range docs {
		er := d.emb
		parentRel := path.Dir(er.rel)
		if parentRel == "." {
			parentRel = ""
		}
		pid := d.m.AnchorID
		if parentRel != "" {
			pid = hostEntryID(d.m.Name, parentRel)
		}
		loc := d.m.Name
		if parentRel != "" {
			loc = d.m.Name + "/" + parentRel
		}
		cid := assign[i]
		clusterDocs[cid] = append(clusterDocs[cid], i)
		points[i] = ClusterPoint{
			ID:           hostEntryID(d.m.Name, er.rel),
			ParentID:     pid,
			Name:         er.name,
			DisplayTitle: er.displayTitle,
			Location:     loc,
			Mime:         er.mime,
			Size:         er.size,
			Snippet:      er.snippet,
			X:            coords[i][0],
			Y:            coords[i][1],
			Cluster:      cid,
			Tags:         d.tags,
		}
		regRels[d.m.Name] = append(regRels[d.m.Name], er.rel)
		if parentRel != "" {
			regRels[d.m.Name] = append(regRels[d.m.Name], parentRel)
		}
	}
	for mname, rels := range regRels {
		s.registerHostEntries(ctx, mname, rels)
	}

	clusters := labelClustersTFIDF(points, clusterDocs, k)

	out := &ClusterMapOut{
		Algorithm:       "e-means",
		Projection:      "UMAP-2D",
		Space:           space,
		AvailableSpaces: availSpaces,
		Model:           modelName,
		ScopeLabel:      scopeLabel,
		TotalDocs:       totalInScope,
		K:          len(clusters),
		Epochs:     epochs,
		ElapsedMs:  time.Since(start).Milliseconds(),
		Clusters:   clusters,
		Points:     points,
	}

	clusterMapCacheMu.Lock()
	if len(clusterMapCache) > 32 {
		clusterMapCache = map[string]clusterMapCacheEntry{}
	}
	clusterMapCache[cacheKey] = clusterMapCacheEntry{key: cacheKey, n: n, out: out}
	clusterMapCacheMu.Unlock()

	return out, nil
}

func runEMeansSpherical(vecs [][]float32, k int) ([]int, float64) {
	n := len(vecs)
	if n == 0 || k <= 1 {
		return make([]int, n), 1.0
	}
	dim := len(vecs[0])
	rng := rand.New(rand.NewSource(42))

	centroids := make([][]float32, k)
	centroids[0] = append([]float32(nil), vecs[rng.Intn(n)]...)
	minDist := make([]float64, n)
	for i := range minDist {
		minDist[i] = 2.0
	}
	for c := 1; c < k; c++ {
		totalW := 0.0
		for i := 0; i < n; i++ {
			d := 1.0 - dotFloat32(vecs[i], centroids[c-1])
			if d < 0 {
				d = 0
			}
			if d < minDist[i] {
				minDist[i] = d
			}
			totalW += minDist[i] * minDist[i]
		}
		chosen := rng.Intn(n)
		if totalW > 0 {
			r := rng.Float64() * totalW
			acc := 0.0
			for i := 0; i < n; i++ {
				acc += minDist[i] * minDist[i]
				if acc >= r {
					chosen = i
					break
				}
			}
		}
		centroids[c] = append([]float32(nil), vecs[chosen]...)
	}

	batchSize := n / 12
	if batchSize < 8 {
		batchSize = 8
	}
	if batchSize > 48 {
		batchSize = 48
	}
	const numEpochs = 3
	stepsPerEpoch := (n + batchSize - 1) / batchSize
	totalSteps := numEpochs * stepsPerEpoch
	const etaMax = 0.45
	const etaMin = 0.04

	order := make([]int, n)
	for i := range order {
		order[i] = i
	}
	assign := make([]int, n)
	bestSim := make([]float64, n)

	step := 0
	for ep := 0; ep < numEpochs; ep++ {
		rng.Shuffle(n, func(i, j int) { order[i], order[j] = order[j], order[i] })
		epochCounts := make([]int, k)

		for start := 0; start < n; start += batchSize {
			end := start + batchSize
			if end > n {
				end = n
			}
			progress := float64(step) / float64(max(totalSteps, 1))
			eta := etaMin + 0.5*(etaMax-etaMin)*(1.0+math.Cos(math.Pi*progress))
			step++

			sums := make([][]float64, k)
			counts := make([]int, k)
			for _, idx := range order[start:end] {
				v := vecs[idx]
				bc := 0
				bs := -2.0
				for c := 0; c < k; c++ {
					s := dotFloat32(v, centroids[c])
					if s > bs {
						bs = s
						bc = c
					}
				}
				assign[idx] = bc
				bestSim[idx] = bs
				counts[bc]++
				epochCounts[bc]++
				if sums[bc] == nil {
					sums[bc] = make([]float64, dim)
				}
				sb := sums[bc]
				for d := 0; d < dim; d++ {
					sb[d] += float64(v[d])
				}
			}

			for c := 0; c < k; c++ {
				if counts[c] == 0 {
					continue
				}
				inv := 1.0 / float64(counts[c])
				sb := sums[c]
				cen := centroids[c]
				var normSq float64
				for d := 0; d < dim; d++ {
					val := (1.0-eta)*float64(cen[d]) + eta*(sb[d]*inv)
					cen[d] = float32(val)
					normSq += val * val
				}
				if normSq > 0 {
					invN := float32(1.0 / math.Sqrt(normSq))
					for d := 0; d < dim; d++ {
						cen[d] *= invN
					}
				}
			}
		}

		for c := 0; c < k; c++ {
			if epochCounts[c] > 0 {
				continue
			}
			worstIdx := 0
			worstSim := 2.0
			for i := 0; i < n; i++ {
				if bestSim[i] < worstSim {
					worstSim = bestSim[i]
					worstIdx = i
				}
			}
			centroids[c] = append([]float32(nil), vecs[worstIdx]...)
			bestSim[worstIdx] = 1.0
		}
	}

	sums := make([][]float64, k)
	counts := make([]int, k)
	for i, v := range vecs {
		bc := 0
		bs := -2.0
		for c := 0; c < k; c++ {
			s := dotFloat32(v, centroids[c])
			if s > bs {
				bs = s
				bc = c
			}
		}
		assign[i] = bc
		counts[bc]++
		if sums[bc] == nil {
			sums[bc] = make([]float64, dim)
		}
		for d := 0; d < dim; d++ {
			sums[bc][d] += float64(v[d])
		}
	}
	for c := 0; c < k; c++ {
		if counts[c] == 0 {
			continue
		}
		var normSq float64
		for d := 0; d < dim; d++ {
			normSq += sums[c][d] * sums[c][d]
		}
		if normSq > 0 {
			invN := 1.0 / math.Sqrt(normSq)
			for d := 0; d < dim; d++ {
				centroids[c][d] = float32(sums[c][d] * invN)
			}
		}
	}
	for i, v := range vecs {
		bc := 0
		bs := -2.0
		for c := 0; c < k; c++ {
			s := dotFloat32(v, centroids[c])
			if s > bs {
				bs = s
				bc = c
			}
		}
		assign[i] = bc
	}
	return assign, float64(numEpochs)
}

func projectUMAP2D(vecs [][]float32) [][2]float64 {
	n := len(vecs)
	coords := make([][2]float64, n)
	if n == 0 {
		return coords
	}
	if n == 1 {
		coords[0] = [2]float64{0.5, 0.5}
		return coords
	}
	dim := len(vecs[0])

	mean := make([]float64, dim)
	for _, v := range vecs {
		for d := 0; d < dim; d++ {
			mean[d] += float64(v[d])
		}
	}
	invN := 1.0 / float64(n)
	for d := 0; d < dim; d++ {
		mean[d] *= invN
	}
	powerAxis := func(orth []float64, seed int64) []float64 {
		r := rand.New(rand.NewSource(seed))
		ax := make([]float64, dim)
		for d := 0; d < dim; d++ {
			ax[d] = r.Float64() - 0.5
		}
		for iter := 0; iter < 14; iter++ {
			next := make([]float64, dim)
			for _, v := range vecs {
				var proj float64
				for d := 0; d < dim; d++ {
					proj += (float64(v[d]) - mean[d]) * ax[d]
				}
				for d := 0; d < dim; d++ {
					next[d] += proj * (float64(v[d]) - mean[d])
				}
			}
			if orth != nil {
				var dot float64
				for d := 0; d < dim; d++ {
					dot += next[d] * orth[d]
				}
				for d := 0; d < dim; d++ {
					next[d] -= dot * orth[d]
				}
			}
			var nsq float64
			for d := 0; d < dim; d++ {
				nsq += next[d] * next[d]
			}
			if nsq > 0 {
				inv := 1.0 / math.Sqrt(nsq)
				for d := 0; d < dim; d++ {
					ax[d] = next[d] * inv
				}
			}
		}
		return ax
	}
	ax1 := powerAxis(nil, 101)
	ax2 := powerAxis(ax1, 202)
	for i, v := range vecs {
		var x, y float64
		for d := 0; d < dim; d++ {
			c := float64(v[d]) - mean[d]
			x += c * ax1[d]
			y += c * ax2[d]
		}
		coords[i] = [2]float64{x * 8.0, y * 8.0}
	}

	if n <= 3 {
		return normalizeCoords(coords)
	}

	knn := 14
	if knn >= n {
		knn = n - 1
	}
	type edge struct {
		u, v int
		w    float64
	}
	target := math.Log2(float64(knn))
	dirW := map[uint64]float64{}

	type nb struct {
		j int
		d float64
	}
	rowBuf := make([]nb, n-1)
	for i := 0; i < n; i++ {
		vi := vecs[i]
		pos := 0
		for j := 0; j < n; j++ {
			if i == j {
				continue
			}
			d := 1.0 - dotFloat32(vi, vecs[j])
			if d < 0 {
				d = 0
			}
			rowBuf[pos] = nb{j: j, d: d}
			pos++
		}
		sort.Slice(rowBuf, func(a, b int) bool { return rowBuf[a].d < rowBuf[b].d })
		rho := rowBuf[0].d
		lo, hi, sigma := 1e-4, 2.0, 0.25
		for it := 0; it < 16; it++ {
			sum := 0.0
			for m := 0; m < knn; m++ {
				dd := rowBuf[m].d - rho
				if dd <= 0 {
					sum += 1.0
				} else {
					sum += math.Exp(-dd / sigma)
				}
			}
			if sum > target {
				hi = sigma
			} else {
				lo = sigma
			}
			sigma = 0.5 * (lo + hi)
		}
		for m := 0; m < knn; m++ {
			dd := rowBuf[m].d - rho
			w := 1.0
			if dd > 0 {
				w = math.Exp(-dd / sigma)
			}
			dirW[(uint64(i)<<32)|uint64(rowBuf[m].j)] = w
		}
	}

	var edges []edge
	seenPair := map[uint64]bool{}
	for key, p := range dirW {
		i := int(key >> 32)
		j := int(key & 0xffffffff)
		a, b := i, j
		if a > b {
			a, b = b, a
		}
		pk := (uint64(a) << 32) | uint64(b)
		if seenPair[pk] {
			continue
		}
		seenPair[pk] = true
		q := dirW[(uint64(j)<<32)|uint64(i)]
		w := p + q - p*q
		if w > 0.02 {
			edges = append(edges, edge{u: a, v: b, w: w})
		}
	}

	const aParam = 1.6
	const bParam = 0.9
	const nEpochs = 120
	const negSamples = 5
	rng := rand.New(rand.NewSource(7))

	for ep := 0; ep < nEpochs; ep++ {
		alpha := 1.0 * (1.0 - float64(ep)/float64(nEpochs))
		if alpha < 0.05 {
			alpha = 0.05
		}
		for _, e := range edges {
			if e.w < 0.5 && rng.Float64() > e.w {
				continue
			}
			dx := coords[e.u][0] - coords[e.v][0]
			dy := coords[e.u][1] - coords[e.v][1]
			distSq := dx*dx + dy*dy + 1e-4
			gradCoeff := (-2.0 * aParam * bParam * math.Pow(distSq, bParam-1.0)) / (1.0 + aParam*math.Pow(distSq, bParam))
			gx := clampF64(gradCoeff*dx, -4.0, 4.0) * alpha
			gy := clampF64(gradCoeff*dy, -4.0, 4.0) * alpha
			coords[e.u][0] += gx
			coords[e.u][1] += gy
			coords[e.v][0] -= gx
			coords[e.v][1] -= gy

			for s := 0; s < negSamples; s++ {
				neg := rng.Intn(n)
				if neg == e.u {
					continue
				}
				rx := coords[e.u][0] - coords[neg][0]
				ry := coords[e.u][1] - coords[neg][1]
				rSq := rx*rx + ry*ry + 1e-3
				repCoeff := (2.0 * bParam) / ((0.001 + rSq) * (1.0 + aParam*math.Pow(rSq, bParam)))
				coords[e.u][0] += clampF64(repCoeff*rx, -4.0, 4.0) * alpha * 0.35
				coords[e.u][1] += clampF64(repCoeff*ry, -4.0, 4.0) * alpha * 0.35
			}
		}
	}

	return normalizeCoords(coords)
}

func clampF64(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func normalizeCoords(coords [][2]float64) [][2]float64 {
	if len(coords) == 0 {
		return coords
	}
	minX, maxX := coords[0][0], coords[0][0]
	minY, maxY := coords[0][1], coords[0][1]
	for _, c := range coords {
		if c[0] < minX {
			minX = c[0]
		}
		if c[0] > maxX {
			maxX = c[0]
		}
		if c[1] < minY {
			minY = c[1]
		}
		if c[1] > maxY {
			maxY = c[1]
		}
	}
	spanX := maxX - minX
	if spanX < 1e-6 {
		spanX = 1
	}
	spanY := maxY - minY
	if spanY < 1e-6 {
		spanY = 1
	}
	out := make([][2]float64, len(coords))
	for i, c := range coords {
		out[i][0] = 0.06 + 0.88*(c[0]-minX)/spanX
		out[i][1] = 0.08 + 0.84*(c[1]-minY)/spanY
	}
	return out
}

var clusterStopwords = map[string]bool{
	"the": true, "and": true, "for": true, "with": true, "from": true, "that": true,
	"this": true, "have": true, "will": true, "your": true, "they": true, "them": true,
	"their": true, "when": true, "what": true, "were": true, "there": true, "where": true,
	"been": true, "into": true, "over": true, "down": true, "away": true, "back": true,
	"just": true, "like": true, "more": true, "some": true, "than": true, "then": true,
	"chorus": true, "written": true, "trad": true, "traditional": true, "lyrics": true,
	"metadata": true, "song": true, "shanty": true, "shanties": true, "public": true,
	"private": true, "author": true, "tags": true, "about": true, "notes": true,
	"well": true, "come": true, "all": true, "you": true, "are": true, "our": true,
	"out": true, "not": true, "but": true, "one": true, "she": true, "her": true,
	"his": true, "him": true, "its": true, "who": true, "was": true, "had": true,
	"can": true, "don": true, "won": true, "ain": true, "now": true, "way": true,
	"hey": true, "boys": true, "lads": true, "old": true, "man": true, "men": true,
	"video": true, "shows": true, "show": true, "clip": true, "scene": true, "person": true,
	"people": true, "wearing": true, "standing": true, "looking": true, "looks": true, "sitting": true,
	"holding": true, "talking": true, "walking": true, "background": true, "screen": true, "text": true,
	"front": true, "around": true, "being": true, "something": true, "another": true, "while": true,
	"before": true, "after": true, "through": true, "appears": true, "overlay": true,
	"caption": true, "reads": true, "says": true, "meme": true, "memes": true, "mp4": true,
	"woman": true, "guy": true, "someone": true, "two": true, "three": true, "other": true,
}

func tokenizeClusterText(s string) []string {
	s = strings.ToLower(s)
	var out []string
	cur := strings.Builder{}
	flush := func() {
		if cur.Len() >= 3 {
			w := cur.String()
			if !clusterStopwords[w] {
				out = append(out, w)
			}
		}
		cur.Reset()
	}
	for _, r := range s {
		if r >= 'a' && r <= 'z' {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

func labelClustersTFIDF(points []ClusterPoint, clusterDocs [][]int, k int) []ClusterTopic {
	docFreq := map[string]int{}
	clusterTF := make([]map[string]float64, k)
	for c := 0; c < k; c++ {
		clusterTF[c] = map[string]float64{}
		seenInCluster := map[string]bool{}
		for _, idx := range clusterDocs[c] {
			p := points[idx]
			for _, w := range tokenizeClusterText(p.DisplayTitle) {
				clusterTF[c][w] += 3.0
				seenInCluster[w] = true
			}
			for _, w := range tokenizeClusterText(p.Snippet) {
				clusterTF[c][w] += 1.0
				seenInCluster[w] = true
			}
		}
		for w := range seenInCluster {
			docFreq[w]++
		}
	}

	var out []ClusterTopic
	for c := 0; c < k; c++ {
		members := clusterDocs[c]
		if len(members) == 0 {
			continue
		}
		var cx, cy float64
		for _, idx := range members {
			cx += points[idx].X
			cy += points[idx].Y
		}
		cx /= float64(len(members))
		cy /= float64(len(members))

		type tw struct {
			w string
			s float64
		}
		var ranked []tw
		for w, tf := range clusterTF[c] {
			idf := math.Log(1.0 + float64(k)/float64(docFreq[w]+1))
			ranked = append(ranked, tw{w: w, s: tf * (0.4 + idf)})
		}
		sort.Slice(ranked, func(i, j int) bool { return ranked[i].s > ranked[j].s })
		var terms []string
		for i := 0; i < len(ranked) && len(terms) < 3; i++ {
			w := ranked[i].w
			terms = append(terms, strings.ToUpper(w[:1])+w[1:])
		}
		label := fmt.Sprintf("Cluster %d", c+1)
		if len(terms) >= 2 {
			label = terms[0] + " & " + terms[1]
		} else if len(terms) == 1 {
			label = terms[0]
		}
		out = append(out, ClusterTopic{
			ID:       c,
			Label:    label,
			Count:    len(members),
			CX:       cx,
			CY:       cy,
			TopTerms: terms,
		})
	}
	return out
}

func centerAndNormalizeVecs(vecs [][]float32) [][]float32 {
	n := len(vecs)
	if n <= 2 {
		return vecs
	}
	dim := len(vecs[0])
	mean := make([]float64, dim)
	for _, v := range vecs {
		for d := 0; d < dim; d++ {
			mean[d] += float64(v[d])
		}
	}
	invN := 1.0 / float64(n)
	for d := 0; d < dim; d++ {
		mean[d] *= invN
	}
	out := make([][]float32, n)
	for i, v := range vecs {
		cv := make([]float32, dim)
		var normSq float64
		for d := 0; d < dim; d++ {
			val := float64(v[d]) - mean[d]
			cv[d] = float32(val)
			normSq += val * val
		}
		if normSq > 1e-12 {
			inv := float32(1.0 / math.Sqrt(normSq))
			for d := 0; d < dim; d++ {
				cv[d] *= inv
			}
		}
		out[i] = cv
	}
	return out
}
