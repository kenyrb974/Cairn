package core

import "strings"

// Mapping is the manual service -> server mapping (mapping.json),
// keyed by service SourceRef string, value is a server SourceRef string.
type Mapping map[string]string

// LinkServices applies the linking rules in order; the first rule that
// matches wins:
//  1. manual mapping
//  2. server external_id == service id (ClientXCMS Pterodactyl module)
//  3. service server hint (ClientXCMS data.server_id)
//  4. the server an extension gives to its own service, when nothing above has it
//  5. same owner email and same name: probable link, never used for actions
func LinkServices(services []Service, servers []Server, mapping Mapping) []Link {
	byRef := make(map[string]Server, len(servers))
	byExternal := make(map[string][]Server)
	byNative := make(map[string][]Server)
	for _, s := range servers {
		byRef[s.Ref.String()] = s
		if s.Ref.System == SystemExtension {
			// Only a person links it: an extension must not attach a server
			// to a customer, nor blur the links of the real panels.
			continue
		}
		if s.ExternalID != "" {
			byExternal[s.ExternalID] = append(byExternal[s.ExternalID], s)
		}
		byNative[s.Ref.ID] = append(byNative[s.Ref.ID], s)
	}

	used := make(map[string]bool)
	var links []Link
	add := func(svc Service, srv Server, method string) {
		links = append(links, Link{Service: svc.Ref, Server: srv.Ref, Method: method})
		used[srv.Ref.String()] = true
	}

	for _, svc := range services {
		if target, ok := mapping[svc.Ref.String()]; ok {
			if srv, ok := byRef[target]; ok {
				add(svc, srv, LinkMapping)
				continue
			}
		}
		if svc.Ref.System == SystemExtension {
			continue // its numbers may be those of another billing system
		}
		if srv, ok := unique(filterSystem(byExternal[svc.Ref.ID], svc.PanelType)); ok {
			add(svc, srv, LinkExternalID)
			continue
		}
		if svc.ServerHint != "" {
			if srv, ok := unique(filterSystem(byNative[svc.ServerHint], svc.PanelType)); ok {
				add(svc, srv, LinkServerHint)
				continue
			}
		}
	}

	// A server claimed by two services through rules 2 or 3 (for example
	// two billing systems with the same service id) is ambiguous: drop
	// those links rather than risk acting on the wrong service.
	claims := map[string]int{}
	for _, l := range links {
		claims[l.Server.String()]++
	}
	kept := links[:0]
	for _, l := range links {
		if claims[l.Server.String()] > 1 && l.Method != LinkMapping {
			continue
		}
		kept = append(kept, l)
	}
	links = kept

	// An extension never takes a server that is already someone's.
	wanted := map[string]int{}
	for _, svc := range services {
		if svc.Ref.System == SystemExtension && svc.ServerRef != "" {
			wanted[svc.ServerRef]++
		}
	}
	mapped := make(map[string]bool, len(links))
	for _, l := range links {
		mapped[l.Service.String()] = true
	}
	for _, svc := range services {
		srv, ok := byRef[svc.ServerRef]
		if svc.Ref.System == SystemExtension && ok && wanted[svc.ServerRef] == 1 && !used[svc.ServerRef] && !mapped[svc.Ref.String()] {
			add(svc, srv, LinkExtension)
		}
	}

	// Rule 5 only for what is still unlinked.
	linked := make(map[string]bool, len(links))
	for _, l := range links {
		linked[l.Service.String()] = true
	}
	for _, svc := range services {
		if linked[svc.Ref.String()] || svc.CustomerEmail == "" || svc.Name == "" || svc.Ref.System == SystemExtension {
			continue
		}
		var match []Server
		for _, srv := range servers {
			if used[srv.Ref.String()] || srv.Ref.System == SystemExtension {
				continue
			}
			if strings.EqualFold(srv.OwnerEmail, svc.CustomerEmail) && strings.EqualFold(srv.Name, svc.Name) {
				match = append(match, srv)
			}
		}
		if srv, ok := unique(match); ok {
			add(svc, srv, LinkProbable)
		}
	}
	return links
}

// filterSystem keeps servers of the panel family the service belongs to.
// An empty panel type keeps everything.
func filterSystem(servers []Server, panelType string) []Server {
	if panelType == "" {
		return servers
	}
	var out []Server
	for _, s := range servers {
		if s.Ref.System == panelType {
			out = append(out, s)
		}
	}
	return out
}

// unique returns the only element, refusing ambiguous matches.
func unique(s []Server) (Server, bool) {
	if len(s) != 1 {
		return Server{}, false
	}
	return s[0], true
}
