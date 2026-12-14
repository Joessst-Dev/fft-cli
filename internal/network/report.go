package network

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/json"
	"html/template"
	"sort"
)

//go:embed report/report.html.tmpl report/report.css report/report.js
var reportAssets embed.FS

var (
	reportTemplate = template.Must(template.ParseFS(reportAssets, "report/report.html.tmpl"))
	reportCSS      = mustAsset("report/report.css")
	reportJS       = mustAsset("report/report.js")
)

func mustAsset(name string) string {
	data, err := reportAssets.ReadFile(name)
	if err != nil {
		panic(err)
	}
	return string(data)
}

// ReportCSP is the page's Content-Security-Policy: nothing may load, connect
// or submit anywhere, and the only script and style that run are the ones fft
// embedded, by hash.
//
// A report holds the tenant's network and is opened in a browser, where
// anything that slipped into a facility's name could try to run. The policy is
// the second wall behind the page writing tenant text only as text: even then,
// nothing in the page can send the data anywhere. It also lets whoever opens
// the file see for themselves that it works offline.
func ReportCSP() string {
	return "default-src 'none'; script-src " + cspHash(reportJS) + "; style-src " + cspHash(reportCSS) +
		"; img-src data:; base-uri 'none'; form-action 'none'"
}

func cspHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}

// pageView is the View as the page carries it: the same document, except that
// a neighbourhood's bundle sets are stored once in BundleSets, however many
// neighbourhoods share them, and the neighbourhood names the ones it has by
// index. The page puts them back before it draws anything, so it draws what
// the View says; '-o json' prints the View itself and is not interned.
//
// Both shadowing fields sit at a shallower depth than the embedded ones they
// replace, so encoding/json writes these and not the View's.
type pageView struct {
	View
	Neighbourhoods map[string]pageNeighbourhood `json:"neighbourhoods"`
	BundleSets     [][]Bundle                   `json:"bundleSets"`
}

// pageNeighbourhood is a Neighbourhood whose Sets[i] is BundleSets[Sets[i]].
// A neighbourhood keeps its own order and count of sets, so the indexes in
// Profiles, Missed and BySource, which count into them, stay as they are.
type pageNeighbourhood struct {
	Neighbourhood
	Sets []int `json:"sets"`
}

// internSets is the View's neighbourhoods with each distinct []Bundle stored
// once. Stores in the same groups are excluded or admitted by the same
// connections for the same reasons, so on a real network three quarters of the
// set bytes were repeats, and a page of 8 MB was a lot to mail.
//
// Distinct is by content, as the bundles encode, and the table is numbered by
// walking the labels in order, so a View always gives the same page.
func internSets(view View) (pageView, error) {
	page := pageView{View: view, Neighbourhoods: make(map[string]pageNeighbourhood, len(view.Neighbourhoods)), BundleSets: [][]Bundle{}}
	labels := make([]string, 0, len(view.Neighbourhoods))
	for label := range view.Neighbourhoods {
		labels = append(labels, label)
	}
	sort.Strings(labels)
	at := map[string]int{}
	for _, label := range labels {
		neighbourhood := view.Neighbourhoods[label]
		indices, err := page.intern(neighbourhood.Sets, at)
		if err != nil {
			return pageView{}, err
		}
		page.Neighbourhoods[label] = pageNeighbourhood{Neighbourhood: neighbourhood, Sets: indices}
	}
	return page, nil
}

// intern is the index of each of sets in the page's table, adding a set the
// first time its content is seen; at maps the encoded sets to their indices.
func (page *pageView) intern(sets [][]Bundle, at map[string]int) ([]int, error) {
	var indices []int
	if sets != nil {
		indices = make([]int, len(sets))
	}
	for i, set := range sets {
		key, err := json.Marshal(set)
		if err != nil {
			return nil, err
		}
		index, seen := at[string(key)]
		if !seen {
			index = len(page.BundleSets)
			at[string(key)] = index
			page.BundleSets = append(page.BundleSets, set)
		}
		indices[i] = index
	}
	return indices, nil
}

// RenderReport writes the view as one self-contained HTML page: the data, the
// script that draws it and its styles, inline. It needs no server and makes no
// request.
func RenderReport(view View) ([]byte, error) {
	title := view.Project
	if title == "" {
		title = "snapshot"
	}
	page, err := internSets(view)
	if err != nil {
		return nil, err
	}
	var buffer bytes.Buffer
	// The view is handed over as a value, not as encoded text: html/template
	// then encodes it as JSON for the script element itself, escaping '<', '>'
	// and '&', so no facility name can close the element and start markup.
	//
	// The script and styles go in unescaped, which is what they must be to run.
	// They are fft's own embedded files, fixed at build time, and the CSP admits
	// exactly them by hash; no tenant text is ever part of them.
	css := template.CSS(reportCSS)  //nolint:gosec // fft's embedded stylesheet, not input
	script := template.JS(reportJS) //nolint:gosec // fft's embedded script, not input
	err = reportTemplate.Execute(&buffer, struct {
		CSP, Title string
		CSS        template.CSS
		JS         template.JS
		View       pageView
	}{CSP: ReportCSP(), Title: title, CSS: css, JS: script, View: page})
	if err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}
