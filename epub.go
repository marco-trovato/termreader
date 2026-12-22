package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"net/url"
	"path"
	"regexp"
	"strings"
)

type epubBook struct {
	zr     *zip.ReadCloser
	files  map[string]*zip.File
	opfDir string
	spine  []string
	titles []string
	title  string
	author string
}

type containerXML struct {
	RootFiles []struct {
		FullPath string `xml:"full-path,attr"`
	} `xml:"rootfiles>rootfile"`
}

type opfPackage struct {
	Metadata struct {
		Title   string `xml:"title"`
		Creator string `xml:"creator"`
	} `xml:"metadata"`
	Manifest []struct {
		ID         string `xml:"id,attr"`
		Href       string `xml:"href,attr"`
		MediaType  string `xml:"media-type,attr"`
		Properties string `xml:"properties,attr"`
	} `xml:"manifest>item"`
	Spine struct {
		TOC   string `xml:"toc,attr"`
		Items []struct {
			IDRef  string `xml:"idref,attr"`
			Linear string `xml:"linear,attr"`
		} `xml:"itemref"`
	} `xml:"spine"`
}

func openEPUB(filename string) (*epubBook, error) {
	zr, err := zip.OpenReader(filename)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filename, err)
	}
	e := &epubBook{zr: zr, files: make(map[string]*zip.File, len(zr.File))}
	for _, f := range zr.File {
		e.files[f.Name] = f
	}

	cxml, err := e.readSmall("META-INF/container.xml", 1<<20)
	if err != nil {
		zr.Close()
		return nil, fmt.Errorf("%s: missing META-INF/container.xml: %w", filename, err)
	}
	var container containerXML
	if err := xml.Unmarshal(cxml, &container); err != nil || len(container.RootFiles) == 0 {
		zr.Close()
		return nil, fmt.Errorf("%s: bad container.xml", filename)
	}
	opfPath := pathClean(container.RootFiles[0].FullPath)
	e.opfDir = path.Dir(opfPath)
	if e.opfDir == "." {
		e.opfDir = ""
	}

	odata, err := e.readSmall(opfPath, 4<<20)
	if err != nil {
		zr.Close()
		return nil, fmt.Errorf("%s: cannot read %s: %w", filename, opfPath, err)
	}
	var opf opfPackage
	if err := xml.Unmarshal(odata, &opf); err != nil {
		zr.Close()
		return nil, fmt.Errorf("%s: bad OPF: %w", filename, err)
	}
	e.title = strings.TrimSpace(opf.Metadata.Title)
	e.author = strings.TrimSpace(opf.Metadata.Creator)
	if e.title == "" {
		e.title = strings.TrimSuffix(pathBase(filename), path.Ext(filename))
	}

	byID := make(map[string]struct{ href, media, props string }, len(opf.Manifest))
	var navHref, ncxHref string
	for _, it := range opf.Manifest {
		byID[it.ID] = struct{ href, media, props string }{it.Href, it.MediaType, it.Properties}
		if strings.Contains(it.Properties, "nav") {
			navHref = it.Href
		}
		if it.MediaType == "application/x-dtbncx+xml" {
			ncxHref = it.Href
		}
	}
	if ncxID := opf.Spine.TOC; ncxID != "" {
		if it, ok := byID[ncxID]; ok {
			ncxHref = it.href
		}
	}

	seen := make(map[string]bool)
	for _, ref := range opf.Spine.Items {
		if strings.EqualFold(ref.Linear, "no") {
			continue
		}
		it, ok := byID[ref.IDRef]
		if !ok {
			continue
		}
		if strings.Contains(it.media, "image") || strings.Contains(it.media, "font") {
			continue
		}
		name := e.resolve(it.href)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		e.spine = append(e.spine, name)
	}
	if len(e.spine) == 0 {
		// Fall back to any XHTML in the manifest.
		for _, it := range opf.Manifest {
			if strings.Contains(it.MediaType, "html") || strings.HasSuffix(strings.ToLower(it.Href), ".html") || strings.HasSuffix(strings.ToLower(it.Href), ".xhtml") {
				e.spine = append(e.spine, e.resolve(it.Href))
			}
		}
	}

	e.titles = make([]string, len(e.spine))
	toc := make(map[string]string)
	if navHref != "" {
		for k, v := range e.parseNav(e.resolve(navHref)) {
			toc[k] = v
		}
	}
	if ncxHref != "" && len(toc) < len(e.spine)/2 {
		for k, v := range e.parseNCX(e.resolve(ncxHref)) {
			if _, ok := toc[k]; !ok {
				toc[k] = v
			}
		}
	}
	for i, name := range e.spine {
		if t, ok := toc[name]; ok {
			e.titles[i] = t
		}
	}
	return e, nil
}

func pathClean(s string) string {
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\\", "/")
	return path.Clean(s)
}

func pathBase(s string) string { return path.Base(strings.ReplaceAll(s, "\\", "/")) }

func (e *epubBook) resolve(href string) string {
	if href == "" {
		return ""
	}
	if i := strings.IndexAny(href, "#?"); i >= 0 {
		href = href[:i]
	}
	if u, err := url.Parse(href); err == nil && u.Path != "" {
		href = u.Path
	}
	if dec, err := url.PathUnescape(href); err == nil {
		href = dec
	}
	href = strings.TrimPrefix(href, "/")
	p := pathClean(href)
	if e.opfDir != "" && !strings.HasPrefix(p, e.opfDir+"/") {
		p = path.Join(e.opfDir, p)
	}
	if _, ok := e.files[p]; ok {
		return p
	}
	// Some archives use a leading "./" or mixed case only in the OPF.
	for name := range e.files {
		if strings.EqualFold(name, p) {
			return name
		}
	}
	return p
}

// resolveIn resolves an href relative to a chapter file (not the OPF dir).
func (e *epubBook) resolveIn(base, href string) string {
	if i := strings.IndexAny(href, "#?"); i >= 0 {
		href = href[:i]
	}
	rooted := strings.HasPrefix(href, "/")
	if u, err := url.Parse(href); err == nil && u.Path != "" {
		href = u.Path
		rooted = strings.HasPrefix(href, "/")
	}
	if dec, err := url.PathUnescape(href); err == nil {
		href = dec
	}
	href = strings.TrimPrefix(href, "/")
	p := pathClean(href)
	if !rooted && path.Dir(base) != "." {
		p = path.Join(path.Dir(base), p)
	}
	if _, ok := e.files[p]; ok {
		return p
	}
	for name := range e.files {
		if strings.EqualFold(name, p) {
			return name
		}
	}
	return ""
}

func (e *epubBook) OpenImage(chapter int, src, recindex, hirecindex string) (io.ReadCloser, error) {
	if src == "" || chapter < 0 || chapter >= len(e.spine) {
		return nil, fmt.Errorf("no image source")
	}
	name := e.resolveIn(e.spine[chapter], src)
	if name == "" {
		return nil, fmt.Errorf("image not in archive: %s", src)
	}
	f, ok := e.files[name]
	if !ok {
		return nil, fmt.Errorf("image not in archive: %s", name)
	}
	return f.Open()
}

// Stylesheet loads a CSS file linked from a chapter.
func (e *epubBook) Stylesheet(chapter int, href string) ([]byte, error) {
	if href == "" || chapter < 0 || chapter >= len(e.spine) {
		return nil, fmt.Errorf("no stylesheet")
	}
	name := e.resolveIn(e.spine[chapter], href)
	if name == "" {
		return nil, fmt.Errorf("stylesheet not in archive: %s", href)
	}
	return e.readSmall(name, maxCSSBytes)
}

func (e *epubBook) readSmall(name string, max int64) ([]byte, error) {
	f, ok := e.files[name]
	if !ok {
		return nil, fmt.Errorf("not in archive: %s", name)
	}
	r, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(io.LimitReader(r, max))
}

var navAnchor = regexp.MustCompile(`(?is)<a\b[^>]*href\s*=\s*["']([^"']+)["'][^>]*>(.*?)</a>`)
var tagStrip = regexp.MustCompile(`(?s)<[^>]*>`)

func (e *epubBook) parseNav(name string) map[string]string {
	out := make(map[string]string)
	if name == "" {
		return out
	}
	data, err := e.readSmall(name, 4<<20)
	if err != nil {
		return out
	}
	for _, m := range navAnchor.FindAllSubmatch(data, -1) {
		label := strings.TrimSpace(string(tagStrip.ReplaceAll(m[2], nil)))
		label = htmlText(label)
		if label == "" {
			continue
		}
		p := e.resolve(string(m[1]))
		if _, ok := out[p]; !ok {
			out[p] = label
		}
	}
	return out
}

func (e *epubBook) parseNCX(name string) map[string]string {
	out := make(map[string]string)
	if name == "" {
		return out
	}
	data, err := e.readSmall(name, 4<<20)
	if err != nil {
		return out
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	var label, src string
	inText := false
	var textBuf bytes.Buffer
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "text":
				inText = true
				textBuf.Reset()
			case "content":
				src = ""
				for _, a := range t.Attr {
					if a.Name.Local == "src" {
						src = a.Value
					}
				}
				if label != "" && src != "" {
					p := e.resolve(src)
					if _, ok := out[p]; !ok {
						out[p] = label
					}
				}
				label, src = "", ""
			}
		case xml.CharData:
			if inText {
				textBuf.Write(t)
			}
		case xml.EndElement:
			if t.Name.Local == "text" {
				inText = false
				label = strings.TrimSpace(htmlText(textBuf.String()))
			}
		}
	}
	return out
}

func htmlText(s string) string {
	r := newHTMLLines(bufio.NewReader(strings.NewReader(s)), nil)
	var b strings.Builder
	for {
		l, err := r.Next()
		if err != nil {
			break
		}
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(l.Text)
	}
	return strings.TrimSpace(b.String())
}

func (e *epubBook) Title() string     { return e.title }
func (e *epubBook) Author() string    { return e.author }
func (e *epubBook) Format() string    { return "EPUB" }
func (e *epubBook) ChapterCount() int { return len(e.spine) }

func (e *epubBook) ChapterTitle(i int) string {
	if i < 0 || i >= len(e.titles) {
		return ""
	}
	if e.titles[i] != "" {
		return e.titles[i]
	}
	return fmt.Sprintf("Chapter %d", i+1)
}

func (e *epubBook) OpenChapter(i int) (LineReader, error) {
	if i < 0 || i >= len(e.spine) {
		return nil, fmt.Errorf("chapter %d out of range", i+1)
	}
	f, ok := e.files[e.spine[i]]
	if !ok {
		return newErrorLines("chapter file not found: " + e.spine[i]), nil
	}
	r, err := f.Open()
	if err != nil {
		return newErrorLines(err.Error()), nil
	}
	hl := newHTMLLines(bufio.NewReaderSize(r, 16*1024), r)
	hl.images, hl.chapter, hl.styles = e, i, e
	return hl, nil
}

func (e *epubBook) Close() error { return e.zr.Close() }
