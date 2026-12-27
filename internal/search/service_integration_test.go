//go:build integration

package search_test

import (
	"context"
	"testing"

	"bookkeeper-server/internal/catalog"
	"bookkeeper-server/internal/search"
	"bookkeeper-server/internal/testutil"
)

func TestSearchServiceFTS(t *testing.T) {
	pool := testutil.NewTestDB(t)
	ctx := context.Background()

	catSvc := catalog.NewService(pool)
	searchSvc := search.NewService(pool, catSvc)

	hash1 := testutil.FakeSHA256("ddia")
	ddia, _, err := catSvc.CreateBookFromIngest(ctx, catalog.IngestBookInput{
		Title:            "Designing Data-Intensive Applications",
		Subtitle:         testutil.StringPtr("The Big Ideas Behind Reliable, Scalable, and Maintainable Systems"),
		Description:      testutil.StringPtr("A deep dive into databases, replication, and consensus."),
		Publisher:        testutil.StringPtr("O'Reilly Media"),
		ISBN13:           testutil.StringPtr("9781449373320"),
		Authors:          []string{"Martin Kleppmann"},
		Tags:             []string{"databases", "distributed-systems"},
		SHA256:           hash1,
		Format:           "pdf",
		MimeType:         "application/pdf",
		SizeBytes:        1000,
		OriginalFilename: "ddia.pdf",
		StorageKey:       hash1[:2] + "/" + hash1 + ".pdf",
	})
	if err != nil {
		t.Fatalf("CreateBookFromIngest(ddia): %v", err)
	}

	hash2 := testutil.FakeSHA256("left-hand")
	leftHand, _, err := catSvc.CreateBookFromIngest(ctx, catalog.IngestBookInput{
		Title:            "The Left Hand of Darkness",
		Description:      testutil.StringPtr("A diplomatic mission on the winter world Gethen; mentions systems of governance."),
		Authors:          []string{"Ursula K. Le Guin"},
		Tags:             []string{"science-fiction", "classic"},
		SHA256:           hash2,
		Format:           "pdf",
		MimeType:         "application/pdf",
		SizeBytes:        2000,
		OriginalFilename: "left-hand.pdf",
		StorageKey:       hash2[:2] + "/" + hash2 + ".pdf",
	})
	if err != nil {
		t.Fatalf("CreateBookFromIngest(left-hand): %v", err)
	}

	// 1. Search by author name
	res, err := searchSvc.Search(ctx, search.Params{Query: "Kleppmann"})
	if err != nil {
		t.Fatalf("Search(Kleppmann): %v", err)
	}
	if res.Total != 1 || len(res.Items) != 1 || res.Items[0].Book.ID != ddia.ID {
		t.Fatalf("Search(Kleppmann) = %+v, want ddia", res)
	}

	// 2. Search by ISBN-13
	res, err = searchSvc.Search(ctx, search.Params{Query: "9781449373320"})
	if err != nil {
		t.Fatalf("Search(isbn): %v", err)
	}
	if res.Total != 1 || res.Items[0].Book.ID != ddia.ID {
		t.Fatalf("Search(isbn) = %+v, want ddia", res)
	}

	// 3. Search by tag + websearch phrase
	res, err = searchSvc.Search(ctx, search.Params{Query: `"left hand"`})
	if err != nil {
		t.Fatalf("Search(phrase): %v", err)
	}
	if res.Total != 1 || res.Items[0].Book.ID != leftHand.ID {
		t.Fatalf("Search(phrase) = %+v, want leftHand", res)
	}

	// 4. Relevance ranking: subtitle/tag match (weight B) beats description-only match (weight C)
	res, err = searchSvc.Search(ctx, search.Params{Query: "systems"})
	if err != nil {
		t.Fatalf("Search(systems): %v", err)
	}
	if res.Total != 2 || len(res.Items) != 2 {
		t.Fatalf("Search(systems) total=%d len=%d, want 2/2", res.Total, len(res.Items))
	}
	if res.Items[0].Book.ID != ddia.ID {
		t.Errorf("expected ddia to rank first for 'systems', got %q", res.Items[0].Book.Title)
	}

	// 5. Trigger updates search_vector automatically when tags are edited
	newTags := []string{"ansible", "hainish"}
	if _, err := catSvc.UpdateBook(ctx, leftHand.ID, catalog.UpdateBookInput{Tags: &newTags}); err != nil {
		t.Fatalf("UpdateBook(tags): %v", err)
	}

	res, err = searchSvc.Search(ctx, search.Params{Query: "hainish"})
	if err != nil {
		t.Fatalf("Search(hainish): %v", err)
	}
	if res.Total != 1 || res.Items[0].Book.ID != leftHand.ID {
		t.Fatalf("Search(hainish) after UpdateBook = %+v, want leftHand", res)
	}
}
