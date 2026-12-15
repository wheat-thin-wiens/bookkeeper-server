package ingest

import (
	"archive/zip"
	"encoding/xml"
	"fmt"
	"io"
	"path"
	"strings"
)

const maxCoverBytes = 10 << 20 // 10 MiB

type epubContainer struct {
	Rootfiles []struct {
		FullPath string `xml:"full-path,attr"`
	} `xml:"rootfiles>rootfile"`
}

type opfPackage struct {
	Metadata opfMetadata `xml:"metadata"`
	Manifest opfManifest `xml:"manifest"`
}

type opfMetadata struct {
	Titles      []string        `xml:"title"`
	Creators    []string        `xml:"creator"`
	Description string          `xml:"description"`
	Publisher   string          `xml:"publisher"`
	Date        string          `xml:"date"`
	Language    string          `xml:"language"`
	Identifiers []opfIdentifier `xml:"identifier"`
	Subjects    []string        `xml:"subject"`
	Meta        []opfMeta       `xml:"meta"`
}

type opfIdentifier struct {
	Scheme string `xml:"scheme,attr"`
	Value  string `xml:",chardata"`
}

type opfMeta struct {
	Name    string `xml:"name,attr"`
	Content string `xml:"content,attr"`
}

type opfManifest struct {
	Items []opfManifestItem `xml:"item"`
}

type opfManifestItem struct {
	ID         string `xml:"id,attr"`
	Href       string `xml:"href,attr"`
	MediaType  string `xml:"media-type,attr"`
	Properties string `xml:"properties,attr"`
}

func extractEPUBMetadata(filePath, filename string) ExtractedMetadata {
	meta := ExtractedMetadata{
		Title: fallbackTitleFromFilename(filename),
	}

	zr, err := zip.OpenReader(filePath)
	if err != nil {
		return meta
	}
	defer func() { _ = zr.Close() }()

	files := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		files[path.Clean(f.Name)] = f
	}

	opfPath, err := findOPFPath(files)
	if err != nil {
		return meta
	}

	opfFile, ok := files[path.Clean(opfPath)]
	if !ok {
		return meta
	}

	opfData, err := readZipFile(opfFile, 4<<20)
	if err != nil {
		return meta
	}

	var pkg opfPackage
	if err := xml.Unmarshal(opfData, &pkg); err != nil {
		return meta
	}

	if len(pkg.Metadata.Titles) > 0 {
		if t := strings.TrimSpace(pkg.Metadata.Titles[0]); t != "" {
			meta.Title = t
		}
		if len(pkg.Metadata.Titles) > 1 {
			meta.Subtitle = ptrIfNonEmpty(pkg.Metadata.Titles[1])
		}
	}

	for _, c := range pkg.Metadata.Creators {
		if name := strings.TrimSpace(c); name != "" {
			meta.Authors = append(meta.Authors, name)
		}
	}

	meta.Description = ptrIfNonEmpty(pkg.Metadata.Description)
	meta.Publisher = ptrIfNonEmpty(pkg.Metadata.Publisher)
	meta.PublishedDate = ptrIfNonEmpty(pkg.Metadata.Date)
	meta.Language = ptrIfNonEmpty(pkg.Metadata.Language)

	for _, id := range pkg.Metadata.Identifiers {
		i10, i13 := parseISBN(id.Value)
		if i10 != nil && meta.ISBN10 == nil {
			meta.ISBN10 = i10
		}
		if i13 != nil && meta.ISBN13 == nil {
			meta.ISBN13 = i13
		}
	}

	for _, subj := range pkg.Metadata.Subjects {
		if tag := strings.TrimSpace(subj); tag != "" {
			meta.Tags = append(meta.Tags, tag)
		}
	}

	if coverItem := findCoverItem(pkg); coverItem != nil {
		opfDir := path.Dir(opfPath)
		coverPath := path.Clean(path.Join(opfDir, coverItem.Href))
		if opfDir == "." {
			coverPath = path.Clean(coverItem.Href)
		}
		if cf, ok := files[coverPath]; ok {
			if data, err := readZipFile(cf, maxCoverBytes); err == nil && len(data) > 0 {
				meta.CoverData = data
				meta.CoverExt = coverExtFromMediaType(coverItem.MediaType, coverItem.Href)
			}
		}
	}

	return meta
}

func findOPFPath(files map[string]*zip.File) (string, error) {
	containerFile, ok := files["META-INF/container.xml"]
	if !ok {
		return "", fmt.Errorf("missing META-INF/container.xml")
	}

	data, err := readZipFile(containerFile, 1<<20)
	if err != nil {
		return "", err
	}

	var c epubContainer
	if err := xml.Unmarshal(data, &c); err != nil {
		return "", err
	}
	if len(c.Rootfiles) == 0 || strings.TrimSpace(c.Rootfiles[0].FullPath) == "" {
		return "", fmt.Errorf("no rootfile in container.xml")
	}
	return c.Rootfiles[0].FullPath, nil
}

func findCoverItem(pkg opfPackage) *opfManifestItem {
	// EPUB 3: properties="cover-image"
	for i := range pkg.Manifest.Items {
		item := &pkg.Manifest.Items[i]
		for _, prop := range strings.Fields(item.Properties) {
			if prop == "cover-image" {
				return item
			}
		}
	}

	// EPUB 2: <meta name="cover" content="cover-id"/>
	var coverID string
	for _, m := range pkg.Metadata.Meta {
		if strings.EqualFold(strings.TrimSpace(m.Name), "cover") {
			coverID = strings.TrimSpace(m.Content)
			break
		}
	}
	if coverID != "" {
		for i := range pkg.Manifest.Items {
			if pkg.Manifest.Items[i].ID == coverID {
				return &pkg.Manifest.Items[i]
			}
		}
	}

	return nil
}

func readZipFile(f *zip.File, maxBytes int64) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()

	return io.ReadAll(io.LimitReader(rc, maxBytes))
}
