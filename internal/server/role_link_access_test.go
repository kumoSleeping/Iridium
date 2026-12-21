package server

import (
	"net/url"
	"slices"
	"testing"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/store"
)

// TestRoleLinkChainAndAccess verifies the unified 5-tier access model and role Link chain:
//   - GET /v1/internal/roles?node=<peer> returns only roles of agents offered by the Link.
//   - POST/PATCH/DELETE /v1/internal/roles?node=<peer> succeeds for Link admin within Offered,
//     rejects unshared agent kinds (403), and rejects Link user (All: true) with 403.
//   - Local user (All: true) reads roles/namepool and all groups, cannot edit config or use host bash.
//   - GET /v1/internal/members/{who} returns MemberCard.Access for both local and linked users.
func TestRoleLinkChainAndAccess(t *testing.T) {
	t.Parallel()
	provider, viewer := start(t), start(t)
	rm, nodeProvider := pairBoth(t, provider, viewer)
	linkID, ok := provider.s.links.Of(viewer.s.self)
	if !ok {
		t.Fatal("missing Link on provider")
	}
	// Create a Link user (All: true, Harness: [claude]) and a Link admin (Admin: true, All: true, Harness: [claude]) on viewer.
	viewerUser := viewer.addGuest("linkuser")
	viewerAdmin := viewer.addGuest("linkadmin")
	if err := viewer.s.setHostAccess(viewerUser, store.Access{All: true}); err != nil {
		t.Fatal(err)
	}
	if err := viewer.s.setHostAccess(viewerAdmin, store.Access{All: true}); err != nil {
		t.Fatal(err)
	}
	var claudeRole, codexRole api.Role
	provider.want(200, "socket", "POST", "/v1/internal/roles", api.NewRole{Name: "SharedClaude", Agent: api.AgentClaude, Persona: "p"}, &claudeRole)
	provider.want(200, "socket", "POST", "/v1/internal/roles", api.NewRole{Name: "PrivateCodex", Agent: api.AgentCodex, Persona: "p"}, &codexRole)

	linkMachine := "link:" + linkID
	provider.want(200, "socket", "PUT", grantPath(linkMachine, viewer.s.personID(viewerUser)), api.MachineGrant{All: true, Harness: []string{"claude"}}, nil)
	provider.want(200, "socket", "PUT", grantPath(linkMachine, viewer.s.personID(viewerAdmin)), api.MachineGrant{Admin: true, All: true, Harness: []string{"claude"}}, nil)

	qNode := "?node=" + url.QueryEscape(nodeProvider)

	// 1. Both Link user and Link admin see only SharedClaude (PrivateCodex is filtered out).
	for _, login := range []string{viewerUser, viewerAdmin} {
		var roles []api.Role
		if code := viewer.asLogin(viewer.s.webToken, login, "GET", "/v1/internal/roles"+qNode, nil, &roles); code != 200 {
			t.Fatalf("GET roles?node by %s: %d", login, code)
		}
		if !slices.ContainsFunc(roles, func(r api.Role) bool { return r.ID == claudeRole.ID }) {
			t.Fatalf("%s missing offered role %s: %+v", login, claudeRole.ID, roles)
		}
		if slices.ContainsFunc(roles, func(r api.Role) bool { return r.ID == codexRole.ID }) {
			t.Fatalf("%s saw unshared role %s: %+v", login, codexRole.ID, roles)
		}
	}

	// 2. Link user cannot create, edit, or delete provider's roles.
	if code := viewer.asLogin(viewer.s.webToken, viewerUser, "POST", "/v1/internal/roles"+qNode, api.NewRole{Name: "NoCreate", Agent: api.AgentClaude, Persona: "p"}, nil); code != 403 {
		t.Fatalf("Link user POST role?node: %d, want 403", code)
	}
	newName := "BlockedEdit"
	if code := viewer.asLogin(viewer.s.webToken, viewerUser, "PATCH", "/v1/internal/roles/"+claudeRole.ID+qNode, api.RolePatch{Name: &newName}, nil); code != 403 {
		t.Fatalf("Link user PATCH role?node: %d, want 403", code)
	}
	if code := viewer.asLogin(viewer.s.webToken, viewerUser, "DELETE", "/v1/internal/roles/"+claudeRole.ID+qNode, nil, nil); code != 403 {
		t.Fatalf("Link user DELETE role?node: %d, want 403", code)
	}

	// An offered template must not be retargeted to a private agent on this Link.
	if code := viewer.asLogin(viewer.s.webToken, viewerAdmin, "PATCH", "/v1/internal/roles/"+claudeRole.ID+qNode, api.RolePatch{Agent: new(api.AgentCodex)}, nil); code != 403 {
		t.Fatalf("Link admin changed an offered template to a private agent: %d", code)
	}

	// 3. Link admin can create, edit, and delete roles for offered agents, but NOT for unshared Codex.
	if code := viewer.asLogin(viewer.s.webToken, viewerAdmin, "POST", "/v1/internal/roles"+qNode, api.NewRole{Name: "UnsharedCodex", Agent: api.AgentCodex, Persona: "p"}, nil); code != 403 {
		t.Fatalf("Link admin POST unshared agent: %d, want 403", code)
	}
	if code := viewer.asLogin(viewer.s.webToken, viewerAdmin, "PATCH", "/v1/internal/roles/"+codexRole.ID+qNode, api.RolePatch{Name: &newName}, nil); code != 403 {
		t.Fatalf("Link admin PATCH unshared role: %d, want 403", code)
	}
	if code := viewer.asLogin(viewer.s.webToken, viewerAdmin, "DELETE", "/v1/internal/roles/"+codexRole.ID+qNode, nil, nil); code != 403 {
		t.Fatalf("Link admin DELETE unshared role: %d, want 403", code)
	}

	var created api.Role
	if code := viewer.asLogin(viewer.s.webToken, viewerAdmin, "POST", "/v1/internal/roles"+qNode, api.NewRole{Name: "LinkMade", Agent: api.AgentClaude, Persona: "p"}, &created); code != 200 {
		t.Fatalf("Link admin POST offered role: %d", code)
	}
	renamed := "LinkRenamed"
	var patched api.Role
	if code := viewer.asLogin(viewer.s.webToken, viewerAdmin, "PATCH", "/v1/internal/roles/"+created.ID+qNode, api.RolePatch{Name: &renamed}, &patched); code != 200 || patched.Name != renamed {
		t.Fatalf("Link admin PATCH offered role: %d %+v", code, patched)
	}
	if code := viewer.asLogin(viewer.s.webToken, viewerAdmin, "DELETE", "/v1/internal/roles/"+created.ID+qNode, nil, nil); code != 200 {
		t.Fatalf("Link admin DELETE offered role: %d", code)
	}

	// 4. Local user (All: true, Admin: false) can read roles and name pool, cannot write config or run host bash.
	if code := viewer.asLogin(viewer.s.webToken, viewerUser, "GET", "/v1/internal/roles", nil, nil); code != 200 {
		t.Fatalf("local user GET roles: %d", code)
	}
	if code := viewer.asLogin(viewer.s.webToken, viewerUser, "GET", "/v1/internal/utils/names", nil, nil); code != 200 {
		t.Fatalf("local user GET names: %d", code)
	}
	if code := viewer.asLogin(viewer.s.webToken, viewerUser, "POST", "/v1/internal/roles", api.NewRole{Name: "LocalNo", Agent: api.AgentClaude, Persona: "p"}, nil); code != 403 {
		t.Fatalf("local user POST role: %d, want 403", code)
	}
	if code := viewer.asLogin(viewer.s.webToken, viewerUser, "POST", "/v1/internal/utils/names", api.NamePoolAdd{Names: []string{"NoAdd"}}, nil); code != 403 {
		t.Fatalf("local user POST names: %d, want 403", code)
	}
	if code := viewer.asLogin(viewer.s.webToken, viewerUser, "GET", "/v1/internal/settings", nil, nil); code != 403 {
		t.Fatalf("local user GET settings: %d, want 403", code)
	}
	if code := viewer.asLogin(viewer.s.webToken, viewerUser, "POST", "/v1/internal/terms/run", map[string]string{"computer": atRef(""), "line": "true"}, nil); code != 403 {
		t.Fatalf("local user POST terms/run: %d, want 403", code)
	}
	// Regression: ?node=<localName|self> must NOT bypass local role/namepool guards.
	viewerGuildUser := viewer.addGuest("guildonly")
	for _, selfRef := range []string{viewer.s.ownName(), viewer.s.self} {
		qSelf := "?node=" + url.QueryEscape(selfRef)
		if code := viewer.asLogin(viewer.s.webToken, viewerUser, "POST", "/v1/internal/roles"+qSelf, api.NewRole{Name: "BypassRole", Agent: api.AgentClaude, Persona: "p"}, nil); code != 403 {
			t.Fatalf("local user POST roles?node=%s: %d, want 403", selfRef, code)
		}
		if code := viewer.asLogin(viewer.s.webToken, viewerUser, "POST", "/v1/internal/utils/names"+qSelf, api.NamePoolAdd{Names: []string{"BypassName"}}, nil); code != 403 {
			t.Fatalf("local user POST names?node=%s: %d, want 403", selfRef, code)
		}
		if code := viewer.asLogin(viewer.s.webToken, viewerGuildUser, "GET", "/v1/internal/utils/names"+qSelf, nil, nil); code != 403 {
			t.Fatalf("unprivileged user GET names?node=%s: %d, want 403", selfRef, code)
		}
	}

	// 5. MemberCard.Access returns accurate tier & manage flag for both local and linked users.
	//    Admin is merged with Bash (kumo #206, #208), so any Member reads and changes host settings
	//    and manages other Members (including on outgoing Links; #612), never Master.
	providerMaster := provider.addPanel("master")
	provider.want(200, "socket", "PUT", "/v1/internal/machines/host/master", api.SetMaster{Who: provider.s.personID(providerMaster)}, nil)
	providerAdmin := provider.addGuest("hostadmin")
	if err := provider.s.setHostAccess(providerAdmin, store.Access{Admin: true, All: true}); err != nil {
		t.Fatal(err)
	}
	if code := provider.asLogin(provider.s.webToken, providerAdmin, "GET", "/v1/internal/settings", nil, nil); code != 200 {
		t.Fatalf("admin GET settings: %d, want 200", code)
	}
	if code := provider.asLogin(provider.s.webToken, providerAdmin, "PUT", "/v1/internal/settings", api.SettingsPatch{Modes: map[string]string{"claude": "bypassPermissions"}}, nil); code != 200 {
		t.Fatalf("admin PUT settings: %d, want 200", code)
	}
	providerUser := provider.addGuest("hostuser")
	if err := provider.s.setHostAccess(providerUser, store.Access{All: true}); err != nil {
		t.Fatal(err)
	}

	// Master viewing local hostuser: Manage=true, All=true, Admin=false.
	var card api.MemberCard
	if code := provider.asLogin(provider.s.webToken, providerMaster, "GET", "/v1/internal/members/"+url.PathEscape(provider.s.personID(providerUser)), nil, &card); code != 200 {
		t.Fatalf("master GET local member card: %d", code)
	}
	if card.Access == nil || card.Access.Machine != store.Host || !card.Access.All || card.Access.Admin || !card.Access.Manage {
		t.Fatalf("local user card access by master: %+v", card.Access)
	}

	// An admin can edit a local user. A user cannot edit an admin.
	card = api.MemberCard{}
	if code := provider.asLogin(provider.s.webToken, providerAdmin, "GET", "/v1/internal/members/"+url.PathEscape(provider.s.personID(providerUser)), nil, &card); code != 200 {
		t.Fatalf("admin GET local user card: %d", code)
	}
	if card.Access == nil || !card.Access.Manage {
		t.Fatalf("admin should manage local user: %+v", card.Access)
	}
	card = api.MemberCard{}
	if code := provider.asLogin(provider.s.webToken, providerUser, "GET", "/v1/internal/members/"+url.PathEscape(provider.s.personID(providerAdmin)), nil, &card); code != 200 {
		t.Fatalf("user GET admin card: %d", code)
	}
	if card.Access == nil || !card.Access.Admin || card.Access.Manage {
		t.Fatalf("user must not manage admin: %+v", card.Access)
	}

	// Master viewing linked viewerAdmin on provider: Machine="link:<id>", Admin=true, Manage=true.
	_ = rm
	card = api.MemberCard{}
	if code := provider.asLogin(provider.s.webToken, providerMaster, "GET", "/v1/internal/members/"+url.PathEscape(viewer.s.personID(viewerAdmin)), nil, &card); code != 200 {
		t.Fatalf("master GET linked member card: %d", code)
	}
	if card.Access == nil || card.Access.Machine != linkMachine || !card.Access.Admin || !card.Access.Bash || !card.Access.Manage {
		t.Fatalf("linked admin card access by master: %+v", card.Access)
	}
	// A non-Master host Member can edit a linked Member as well as a linked Restricted user (#612).
	card = api.MemberCard{}
	if code := provider.asLogin(provider.s.webToken, providerAdmin, "GET", "/v1/internal/members/"+url.PathEscape(viewer.s.personID(viewerAdmin)), nil, &card); code != 200 {
		t.Fatalf("host admin GET linked admin card: %d", code)
	}
	if card.Access == nil || !card.Access.Admin || !card.Access.Manage {
		t.Fatalf("non-master host admin should manage linked admin: %+v", card.Access)
	}
	card = api.MemberCard{}
	if code := provider.asLogin(provider.s.webToken, providerAdmin, "GET", "/v1/internal/members/"+url.PathEscape(viewer.s.personID(viewerUser)), nil, &card); code != 200 {
		t.Fatalf("host admin GET linked user card: %d", code)
	}
	if card.Access == nil || card.Access.Machine != linkMachine || !card.Access.All || !card.Access.Manage {
		t.Fatalf("host admin should manage linked user: %+v", card.Access)
	}

	// 6. Update, Link sync, storage, harness, and Links: Admin (merged with Bash) matches Master; Users are refused.
	for _, who := range []string{providerMaster, providerAdmin} {
		if code := provider.asLogin(provider.s.webToken, who, "POST", "/v1/internal/update", nil, nil); code != 409 {
			t.Fatalf("%s POST update (no updater): %d, want 409", who, code)
		}
		if code := provider.asLogin(provider.s.webToken, who, "GET", "/v1/internal/storage", nil, nil); code != 200 {
			t.Fatalf("%s GET storage: %d, want 200", who, code)
		}
		if code := provider.asLogin(provider.s.webToken, who, "PUT", "/v1/internal/apps/"+url.PathEscape(rm.App)+"/sync", api.SyncSet{On: false}, nil); code == 403 {
			t.Fatalf("%s PUT sync: %d", who, code)
		}
	}
	if code := provider.asLogin(provider.s.webToken, providerUser, "POST", "/v1/internal/update", nil, nil); code != 403 {
		t.Fatalf("user POST update: %d, want 403", code)
	}
	if code := provider.asLogin(provider.s.webToken, providerUser, "GET", "/v1/internal/storage", nil, nil); code != 403 {
		t.Fatalf("user GET storage: %d, want 403", code)
	}
	if code := provider.asLogin(provider.s.webToken, providerUser, "POST", "/v1/internal/storage", spaceRequest{Action: "locations"}, nil); code != 403 {
		t.Fatalf("user POST storage locations: %d, want 403", code)
	}
	if code := provider.asLogin(provider.s.webToken, providerAdmin, "GET", "/v1/internal/serverlinks", nil, nil); code != 200 {
		t.Fatalf("admin GET serverlinks: %d, want 200", code)
	}
	on := true
	if code := provider.asLogin(provider.s.webToken, providerAdmin, "PATCH", "/v1/internal/serverlinks/"+linkID, api.ServerLinkPatch{On: &on}, nil); code != 200 {
		t.Fatalf("admin PATCH serverlinks: %d, want 200", code)
	}
	if code := provider.asLogin(provider.s.webToken, providerAdmin, "POST", "/v1/internal/apps", api.NewApp{Name: "AdminBot"}, nil); code != 200 {
		t.Fatalf("admin POST apps: %d, want 200", code)
	}
	if code := provider.asLogin(provider.s.webToken, providerAdmin, "GET", "/v1/internal/quota", nil, nil); code != 200 {
		t.Fatalf("admin GET quota: %d, want 200", code)
	}
}
