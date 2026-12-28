package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNativeDocumentMoveKeepsIdentityAndSyncsFolder(t *testing.T) {
	nas, cloud := syncTestServer(t, "nas"), syncTestServer(t, "aws")
	syncPut(t, nas, "学习路线.md", "# Learning plan\n")
	peer := testPeer(t, cloud, nil)
	if err := nas.runFileSync(peer, false); err != nil {
		t.Fatal(err)
	}
	before, ok := nas.syncPathItem("学习路线.md")
	if !ok {
		t.Fatal("missing document identity")
	}
	if err := os.Mkdir(filepath.Join(nas.contentDir, "kaoyan"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(nas.contentDir, "学习路线.md"), filepath.Join(nas.contentDir, "kaoyan", "学习路线.md")); err != nil {
		t.Fatal(err)
	}
	refreshTest(t, nas)
	after, ok := nas.syncPathItem("kaoyan/学习路线.md")
	if !ok || after.ID != before.ID || after.Hash != before.Hash || after.Deleted {
		t.Fatal("move became delete/recreate")
	}
	if err := nas.runFileSyncMode(peer, false, false); err != nil {
		t.Fatal(err)
	}
	assertFile(t, cloud, "kaoyan/学习路线.md", []byte("# Learning plan\n"))
	if _, err := os.Stat(filepath.Join(cloud.contentDir, "学习路线.md")); !os.IsNotExist(err) {
		t.Fatal("cloud kept old path")
	}
	remote, ok := cloud.syncPathItem("kaoyan/学习路线.md")
	if !ok || remote.ID != before.ID {
		t.Fatal("cloud move changed identity")
	}
}
