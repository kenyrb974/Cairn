package core

import "testing"

func TestExtensionServersAreLinkedByHandOnly(t *testing.T) {
	svc := Service{Ref: SourceRef{"clientxcms", "main", "12"}, Name: "game", CustomerEmail: "a@example.net", ServerHint: "5"}
	ext := Server{Ref: SourceRef{SystemExtension, "com.example.x", "5"}, Name: "game", OwnerEmail: "a@example.net", ExternalID: "12"}
	if l := LinkServices([]Service{svc}, []Server{ext}, nil); len(l) != 0 {
		t.Fatalf("linked alone: %+v", l)
	}
	l := LinkServices([]Service{svc}, []Server{ext}, Mapping{svc.Ref.String(): ext.Ref.String()})
	if len(l) != 1 || l[0].Method != LinkMapping {
		t.Fatalf("mapping: %+v", l)
	}
	// It does not blur the link of a real server either.
	real := Server{Ref: SourceRef{"pterodactyl", "eu", "5"}}
	if l := LinkServices([]Service{svc}, []Server{ext, real}, nil); len(l) != 1 || l[0].Server != real.Ref {
		t.Fatalf("real server: %+v", l)
	}
}
