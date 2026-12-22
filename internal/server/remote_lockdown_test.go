package server

import (
	"bytes"
	"fmt"
	"net/http"
	"testing"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/ident"
	"github.com/kumoSleeping/iridium/internal/place"
	"github.com/kumoSleeping/iridium/internal/satori"
)

func TestRemoteLockdown(t *testing.T) {
	t.Parallel()
	l := startWith(t, withStartedDiscover(t))

	app, _, err := l.s.gate().CreateApp("remote-pc", api.TypeComputer)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.s.gate().SetOwner(app.ID, l.s.meID()); err != nil {
		t.Fatal(err)
	}
	machine := app.ID
	remoteDir := "/work"
	remoteGroupPath := place.Key(place.Place{App: machine, Path: remoteDir})

	remoteWS, err := l.s.m.CreateWorkspace(remoteGroupPath, "remote-proj", "")
	if err != nil {
		t.Fatal(err)
	}
	localWS, err := l.s.m.CreateWorkspace(l.work, "local-proj", "")
	if err != nil {
		t.Fatal(err)
	}

	var remoteMade satori.Channel
	l.wantSat(http.StatusOK, "web", "channel.create", createBody(api.NewSession{Cwd: atComputer("remote-pc", remoteDir)}), &remoteMade)
	remoteCh := remoteMade.ID
	var remoteSubMade satori.Channel
	l.wantSat(http.StatusOK, "web", "channel.create", createBody(api.NewSession{Cwd: atComputer("remote-pc", remoteDir+"/sub")}), &remoteSubMade)

	localCh := l.create(http.StatusOK, "web", api.NewSession{Agent: api.AgentClaude, Cwd: atHost(l.work)})
	localAgent := l.agentOf(localCh)

	// Remote guild: rename, colour, path, parent and avatar changes are forbidden; cross-machine order stays allowed.
	l.want(http.StatusForbidden, "web", "PATCH", fmt.Sprintf("/v1/internal/guilds/%d", remoteWS.ID), api.GuildPatch{Name: new("nope")}, nil)
	l.want(http.StatusForbidden, "web", "PATCH", fmt.Sprintf("/v1/internal/guilds/%d", remoteWS.ID), api.GuildPatch{Color: new(api.ColorGreen)}, nil)
	l.want(http.StatusForbidden, "web", "PATCH", fmt.Sprintf("/v1/internal/guilds/%d", remoteWS.ID), api.GuildPatch{Path: new(atHost(l.work))}, nil)
	l.want(http.StatusForbidden, "web", "PATCH", fmt.Sprintf("/v1/internal/guilds/%d", remoteWS.ID), api.GuildPatch{Parent: &localWS.ID}, nil)
	l.want(http.StatusForbidden, "web", "PUT", fmt.Sprintf("/v1/internal/guilds/%d/avatar", remoteWS.ID), bytes.NewReader(nil), nil)
	l.want(http.StatusForbidden, "web", "DELETE", fmt.Sprintf("/v1/internal/guilds/%d/avatar", remoteWS.ID), nil, nil)
	l.want(http.StatusOK, "web", "PATCH", fmt.Sprintf("/v1/internal/guilds/%d", remoteWS.ID), api.GuildPatch{Position: new(0)}, nil)

	// Local guild: rename stays allowed.
	l.want(http.StatusOK, "web", "PATCH", fmt.Sprintf("/v1/internal/guilds/%d", localWS.ID), api.GuildPatch{Name: new("renamed-local")}, nil)

	// Remote folder marks: colour, pin and order are forbidden.
	for _, data := range []map[string]any{
		{"color": "green"},
		{"pinned": true},
		{"order": 1},
	} {
		l.wantSat(http.StatusForbidden, "web", "channel.update", map[string]any{
			"channel_id": satori.FolderPrefix + remoteGroupPath,
			"_data":      data,
		}, nil)
	}
	// Remote subfolder under a remote group path: forbidden too.
	l.wantSat(http.StatusForbidden, "web", "channel.update", map[string]any{
		"channel_id": satori.FolderPrefix + remoteGroupPath + "/sub",
		"_data":      map[string]any{"color": "blue"},
	}, nil)

	// Remote channel.update: name, color, pinned, order and workspace are forbidden.
	for _, body := range []map[string]any{
		{"channel_id": remoteCh, "data": map[string]any{"name": "nope"}},
		{"channel_id": remoteCh, "_data": map[string]any{"color": "red"}},
		{"channel_id": remoteCh, "_data": map[string]any{"pinned": true}},
		{"channel_id": remoteCh, "_data": map[string]any{"order": 5}},
		{"channel_id": remoteCh, "_data": map[string]any{"workspace": localWS.ID}},
	} {
		l.wantSat(http.StatusForbidden, "web", "channel.update", body, nil)
	}
	// Archiving and restoring a remote channel stay allowed (docs/plan.md).
	l.wantSat(http.StatusOK, "web", "channel.update", map[string]any{"channel_id": remoteCh, "_data": map[string]any{"archived": true}}, nil)
	l.wantSat(http.StatusOK, "web", "channel.update", map[string]any{"channel_id": remoteCh, "_data": map[string]any{"archived": false}}, nil)

	// Remote channel profile and avatar endpoints are forbidden.
	l.want(http.StatusForbidden, "web", "PATCH", "/v1/internal/channels/"+remoteCh, api.ChannelPatch{Name: new("nope")}, nil)
	l.want(http.StatusForbidden, "web", "PUT", "/v1/internal/channels/"+remoteCh+"/avatar", bytes.NewReader(nil), nil)
	l.want(http.StatusForbidden, "web", "DELETE", "/v1/internal/channels/"+remoteCh+"/avatar", nil, nil)
	l.want(http.StatusForbidden, "web", "PATCH", "/v1/internal/channels/"+remoteCh+"/members/"+ident.AgentOf(l.s.self, localAgent), api.MemberPatch{Nick: new("nope")}, nil)

	// Local channel profile rename stays allowed.
	l.want(http.StatusOK, "web", "PATCH", "/v1/internal/channels/"+localCh, api.ChannelPatch{Name: new("ok-local")}, nil)
}
