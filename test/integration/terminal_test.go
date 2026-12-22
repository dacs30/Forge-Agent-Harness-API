//go:build integration

package integration

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"haas/internal/adapters/httpapi"
)

func TestTerminal(t *testing.T) {
	t.Parallel()
	s := newJobServer(t, nil)
	env := s.env(alpineImage)
	conn, resp, err := websocket.DefaultDialer.Dial(
		"ws"+strings.TrimPrefix(s.http.URL, "http")+"/v1/environments/"+env+"/exec/ws?cmd=sh&working_dir=/tmp",
		http.Header{"Authorization": {"Bearer " + integrationAPIKey}})
	if err != nil {
		t.Fatalf("%v (response %v)", err, resp)
	}
	defer conn.Close()
	if err := conn.SetReadDeadline(time.Now().Add(20 * time.Second)); err != nil {
		t.Fatal(err)
	}
	for _, msg := range []httpapi.WSInputMessage{
		{Type: "resize", Cols: 123, Rows: 45},
		{Type: "input", Data: "stty size; pwd; exit 7\n"},
	} {
		if err := conn.WriteJSON(msg); err != nil {
			t.Fatal(err)
		}
	}
	var output strings.Builder
	for {
		var msg httpapi.WSOutputMessage
		if err := conn.ReadJSON(&msg); err != nil {
			t.Fatalf("%v after output %q", err, output.String())
		}
		if msg.Stream == "exit" {
			if msg.Data != "7" || !strings.Contains(output.String(), "45 123") || !strings.Contains(output.String(), "/tmp\r\n") {
				t.Fatalf("exit %s after output %q", msg.Data, output.String())
			}
			return
		}
		output.WriteString(msg.Data)
	}
}
