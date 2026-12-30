package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

type syncAction struct {
	Target  string    `json:"target"`
	Command syncApply `json:"command"`
	Done    bool      `json:"done"`
}
type syncBatch struct {
	ID        string            `json:"id"`
	Peer      string            `json:"peer"`
	Actions   []syncAction      `json:"actions"`
	Common    []syncItem        `json:"common"`
	Conflicts []string          `json:"conflicts"`
	AckLocal  bool              `json:"ackLocal"`
	AckRemote bool              `json:"ackRemote"`
	Paths     map[string]string `json:"paths,omitempty"`
}
type syncPeer struct {
	base, token, user, password string
	client                      *http.Client
}
type syncHTTPError struct {
	Status    int
	RetryAt   time.Time
	Scheduled bool
}

func (e syncHTTPError) Error() string {
	if e.Scheduled {
		return "云端处于休息时段，待下次在线窗口恢复同步"
	}
	return fmt.Sprintf("云端同步接口返回 HTTP %d", e.Status)
}

func cloneSyncBatch(batch *syncBatch) *syncBatch {
	if batch == nil {
		return nil
	}
	data, _ := json.Marshal(batch)
	var copy syncBatch
	_ = json.Unmarshal(data, &copy)
	return &copy
}
func configuredPeer() (*syncPeer, error) {
	address := strings.TrimSuffix(os.Getenv("SYNC_REMOTE_URL"), "/")
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("请先配置 HTTPS 云端文档服务地址")
	}
	token := os.Getenv("WRITE_TOKEN")
	user := os.Getenv("BASIC_USER")
	password := os.Getenv("BASIC_PASSWORD")
	if token == "" || user == "" || password == "" {
		return nil, errors.New("服务端机器认证配置尚未接入")
	}
	return &syncPeer{base: address, token: token, user: user, password: password, client: &http.Client{Timeout: 25 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("同步接口不应跳转到登录页") }}}, nil
}
func (p *syncPeer) request(method, path string, data []byte, contentType string) ([]byte, http.Header, error) {
	req, err := http.NewRequest(method, p.base+"/api/v1/sync/"+path, bytes.NewReader(data))
	if err != nil {
		return nil, nil, errors.New("invalid sync request")
	}
	req.SetBasicAuth(p.user, p.password)
	req.Header.Set("X-API-Write-Token", p.token)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	response, err := p.client.Do(req)
	if err != nil {
		return nil, nil, errors.New("无法连接云端同步接口")
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	if err != nil {
		return nil, nil, errors.New("无法读取云端响应")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		var detail struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(body, &detail)
		return nil, nil, syncHTTPError{Status: response.StatusCode, RetryAt: parseSyncRetryAfter(response.Header.Get("Retry-After"), time.Now()), Scheduled: response.StatusCode == 503 && detail.Error == "scheduled_shutdown"}
	}
	return body, response.Header, nil
}
func (p *syncPeer) json(method, path string, input, output interface{}) error {
	var data []byte
	var err error
	if input != nil {
		data, err = json.Marshal(input)
		if err != nil {
			return err
		}
	}
	body, headers, err := p.request(method, path, data, "application/json")
	if err != nil {
		return err
	}
	if !strings.Contains(headers.Get("Content-Type"), "application/json") {
		return errors.New("远端是登录/代理页面，尚未提供同步 API")
	}
	if output != nil && json.Unmarshal(body, output) != nil {
		return errors.New("远端同步协议不兼容")
	}
	return nil
}
func operationID(target string, item syncItem) string {
	return hashBytes([]byte(target + "/" + item.ID + "/" + item.Revision + "/" + item.Path))
}
func itemMap(items []syncItem) map[string]syncItem {
	result := map[string]syncItem{}
	for _, item := range items {
		result[item.ID] = item
	}
	return result
}
func planSync(local, remote syncManifest, base map[string]syncItem) (*syncBatch, error) {
	if remote.Protocol != 1 || remote.Node == "" || remote.Node == local.Node || remote.Role != "aws" {
		return nil, errors.New("远端尚未成为独立 AWS 文档副本；不能同步到 NAS 自己")
	}
	for _, item := range remote.Items {
		if !validSyncID(item.ID) || !validSyncID(item.Revision) {
			return nil, errors.New("远端文章身份无效")
		}
		if _, e := cleanContentPath(item.Path, false); e != nil {
			return nil, errors.New("远端文章路径无效")
		}
		if item.Kind != "directory" && item.Kind != "file" {
			return nil, errors.New("远端文章类型无效")
		}
	}
	id, err := randomID()
	if err != nil {
		return nil, err
	}
	batch := &syncBatch{ID: id, Peer: remote.Node, Paths: map[string]string{}}
	for _, item := range local.Items {
		batch.Paths[item.ID] = item.Path
	}
	for _, item := range remote.Items {
		batch.Paths[item.ID] = item.Path
	}
	l, r := itemMap(local.Items), itemMap(remote.Items)
	// During first merge, identical copies at the same path may adopt NAS IDs.
	for lid, left := range l {
		if _, ok := r[lid]; ok {
			continue
		}
		for rid, right := range r {
			if lid != rid && sameSyncValue(left, right) {
				cmd := syncApply{Operation: operationID(remote.Node, left), Expected: right.Revision, OldID: rid, Item: left}
				batch.Actions = append(batch.Actions, syncAction{Target: "remote", Command: cmd})
				delete(r, rid)
				r[lid] = left
				batch.Common = append(batch.Common, left)
				delete(l, lid)
				delete(r, lid)
				break
			}
		}
	}
	ids := map[string]bool{}
	for id := range l {
		ids[id] = true
	}
	for id := range r {
		ids[id] = true
	}
	for id := range ids {
		left, lok := l[id]
		right, rok := r[id]
		previous, bok := base[id]
		if lok && rok && sameSyncValue(left, right) {
			if left.Revision != right.Revision {
				cmd := syncApply{Operation: operationID(remote.Node, left), Expected: right.Revision, Item: left}
				batch.Actions = append(batch.Actions, syncAction{Target: "remote", Command: cmd})
			}
			batch.Common = append(batch.Common, left)
			continue
		}
		var source, target syncItem
		destination := ""
		exists := false
		if !bok {
			if lok && !rok {
				source = left
				destination = "remote"
			} else if rok && !lok {
				source = right
				destination = "local"
			} else {
				batch.Conflicts = append(batch.Conflicts, id)
				continue
			}
		} else {
			lc := lok && left.Revision != previous.Revision
			rc := rok && right.Revision != previous.Revision
			if lc && rc {
				batch.Conflicts = append(batch.Conflicts, id)
				continue
			}
			if lc {
				source = left
				target = right
				exists = rok
				destination = "remote"
			} else if rc {
				source = right
				target = left
				exists = lok
				destination = "local"
			} else {
				continue
			}
		}
		if destination == "" {
			continue
		}
		expected := ""
		if exists {
			expected = target.Revision
		}
		if !bok {
			if destination == "remote" {
				target = right
				exists = rok
			} else {
				target = left
				exists = lok
			}
			if exists {
				expected = target.Revision
			}
		}
		targetNode := remote.Node
		if destination == "local" {
			targetNode = local.Node
		}
		cmd := syncApply{Operation: operationID(targetNode, source), Expected: expected, Item: source}
		batch.Actions = append(batch.Actions, syncAction{Target: destination, Command: cmd})
	}
	// Shared paths with distinct IDs must not overwrite one another.
	for i := range batch.Actions {
		action := &batch.Actions[i]
		if action.Command.OldID != "" {
			continue
		}
		targets := r
		if action.Target == "local" {
			targets = l
		}
		for otherID, other := range targets {
			if otherID != action.Command.Item.ID && other.Path == action.Command.Item.Path {
				batch.Conflicts = append(batch.Conflicts, action.Command.Item.ID)
				action.Done = true
			}
		}
	}
	sort.SliceStable(batch.Actions, func(i, j int) bool {
		priority := func(a syncAction) int {
			item := a.Command.Item
			if item.Deleted {
				if item.Kind == "directory" {
					return 6
				}
				if imageType(item.Path) != "" {
					return 5
				}
				return 4
			}
			if item.Kind == "directory" {
				if a.Command.Expected != "" {
					return 7
				}
				return 0
			}
			if imageType(item.Path) != "" {
				return 1
			}
			return 2
		}
		pi, pj := priority(batch.Actions[i]), priority(batch.Actions[j])
		if pi != pj {
			return pi < pj
		}
		if pi == 6 {
			return strings.Count(batch.Actions[i].Command.Item.Path, "/") > strings.Count(batch.Actions[j].Command.Item.Path, "/")
		}
		return batch.Actions[i].Command.Item.Path < batch.Actions[j].Command.Item.Path
	})
	return batch, nil
}
func (s *Server) copyBlobToPeer(p *syncPeer, item syncItem) error {
	data, err := os.ReadFile(s.blobPath(item.Hash))
	if err != nil || hashBytes(data) != item.Hash {
		return errors.New("本地版本快照缺失")
	}
	for offset := 0; offset < len(data) || offset == 0; {
		end := offset + (1 << 20)
		if end > len(data) {
			end = len(data)
		}
		var result map[string]int64
		body, _, err := p.request("PUT", "blobs/"+item.Hash+"?offset="+strconv.Itoa(offset)+"&size="+strconv.Itoa(len(data)), data[offset:end], "application/octet-stream")
		if err != nil {
			return err
		}
		if json.Unmarshal(body, &result) != nil {
			return errors.New("图片传输协议不兼容")
		}
		if end == len(data) {
			break
		}
		offset = end
	}
	return nil
}
func (s *Server) copyBlobFromPeer(p *syncPeer, item syncItem) error {
	if data, err := os.ReadFile(s.blobPath(item.Hash)); err == nil && hashBytes(data) == item.Hash {
		return nil
	}
	var all []byte
	for offset := int64(0); ; {
		data, headers, err := p.request("GET", "blobs/"+item.Hash+"?offset="+strconv.FormatInt(offset, 10)+"&limit=1048576", nil, "")
		if err != nil {
			return err
		}
		size, e := strconv.ParseInt(headers.Get("X-Blob-Size"), 10, 64)
		if e != nil || size < 0 || size > maxUploadFile {
			return errors.New("远端资源大小无效")
		}
		all = append(all, data...)
		offset += int64(len(data))
		if offset == size {
			break
		}
		if len(data) == 0 || offset > size {
			return errors.New("远端资源未完整传输")
		}
	}
	if hashBytes(all) != item.Hash {
		return errors.New("远端资源校验失败")
	}
	s.apiWriteMu.Lock()
	defer s.apiWriteMu.Unlock()
	return s.cacheSyncBlob(all)
}

func (s *Server) runFileSync(p *syncPeer, dryRun bool) error {
	return s.runFileSyncMode(p, dryRun, true)
}

func (s *Server) runFileSyncMode(p *syncPeer, dryRun, cleanup bool) error {
	if !s.fileSyncRunMu.TryLock() {
		return errSyncBusy
	}
	defer s.fileSyncRunMu.Unlock()
	s.apiWriteMu.Lock()
	if err := s.refreshSyncLocked(); err != nil {
		s.apiWriteMu.Unlock()
		return err
	}
	local := s.syncManifestLocked()
	localRequest := s.fileSync.LocalSyncRequested
	s.fileSync.RetrySync = !dryRun
	now := time.Now()
	ready, err := syncNextAvailability(now)
	if err != nil {
		s.apiWriteMu.Unlock()
		s.recordSyncFailure(err, nil)
		return err
	}
	if retry, e := time.Parse(time.RFC3339Nano, s.fileSync.RetryNotBefore); s.fileSync.RetryEnforced && e == nil && retry.After(ready) {
		ready = retry
	}
	if ready.After(now) {
		s.apiWriteMu.Unlock()
		err := syncHTTPError{Status: 503, RetryAt: ready, Scheduled: true}
		s.recordSyncFailure(err, nil)
		return err
	}
	s.fileSync.RetryNotBefore = ""
	s.fileSync.LastJob = syncJob{Status: "running", Started: utcNow()}
	if err := s.saveSyncLocked(); err != nil {
		s.apiWriteMu.Unlock()
		return err
	}
	s.apiWriteMu.Unlock()
	var remote syncManifest
	if err := p.json("GET", "manifest", nil, &remote); err != nil {
		s.recordSyncFailure(err, nil)
		return err
	}
	s.apiWriteMu.Lock()
	base := map[string]syncItem{}
	for id, item := range s.fileSync.Peers[remote.Node] {
		base[id] = item
	}
	pending := cloneSyncBatch(s.fileSync.Pending)
	s.apiWriteMu.Unlock()
	var batch *syncBatch
	if remote.Protocol != 1 || remote.Node == local.Node || remote.Role != "aws" {
		err = errors.New("远端尚未成为独立 AWS 文档副本；不能同步到 NAS 自己")
	}
	if pending != nil && pending.Peer != remote.Node {
		err = errors.New("有另一云端副本的未完成批次；请先恢复原同步连接")
	}
	if err != nil {
		s.recordSyncFailure(err, nil)
		return err
	}
	if !dryRun && pending != nil && pending.Peer == remote.Node {
		batch = pending
	} else {
		batch, err = planSync(local, remote, base)
	}
	if err != nil {
		s.recordSyncFailure(err, nil)
		return err
	}
	if dryRun {
		s.finishSyncJob("preview", fmt.Sprintf("预计处理 %d 项，%d 项冲突；未写入远端", len(batch.Actions), len(batch.Conflicts)), batch)
		return nil
	}
	// Routine daytime checks need no new acknowledgment batch when both manifests agree.
	if !cleanup && pending == nil && len(batch.Actions) == 0 && len(batch.Conflicts) == 0 {
		s.apiWriteMu.Lock()
		common := map[string]syncItem{}
		for _, item := range batch.Common {
			common[item.ID] = item
		}
		s.fileSync.Peers[remote.Node] = common
		if localRequest > s.fileSync.LocalSyncCompleted {
			s.fileSync.LocalSyncCompleted = localRequest
		}
		if interval, e := effectiveSyncInterval(s.fileSync); e == nil && interval > 0 {
			s.fileSync.LastPeriodic = utcNow()
		}
		err = s.saveSyncLocked()
		s.apiWriteMu.Unlock()
		if err != nil {
			return err
		}
		s.finishSyncJob("complete", "双方没有待处理变更", nil)
		return nil
	}
	s.apiWriteMu.Lock()
	s.fileSync.Pending = cloneSyncBatch(batch)
	s.fileSync.LastJob.ID = batch.ID
	if err := s.saveSyncLocked(); err != nil {
		s.apiWriteMu.Unlock()
		return err
	}
	s.apiWriteMu.Unlock()
	for i := range batch.Actions {
		action := &batch.Actions[i]
		if action.Done {
			continue
		}
		item := action.Command.Item
		if !item.Deleted && item.Kind != "directory" {
			if action.Target == "remote" {
				err = s.copyBlobToPeer(p, item)
			} else {
				err = s.copyBlobFromPeer(p, item)
			}
			if err != nil {
				s.recordSyncFailure(err, batch)
				return err
			}
		}
		if action.Target == "remote" {
			var result syncItem
			err = p.json("POST", "apply", action.Command, &result)
		} else {
			s.apiWriteMu.Lock()
			_, err = s.applySyncLocked(action.Command)
			s.apiWriteMu.Unlock()
		}
		if err != nil {
			var status syncHTTPError
			conflict := errors.As(err, &status) && status.Status == 409
			if action.Target == "local" {
				message := err.Error()
				conflict = strings.Contains(message, "revision changed") || strings.Contains(message, "path belongs") || strings.Contains(message, "referenced") || strings.Contains(message, "outside this batch")
			}
			if !conflict {
				s.recordSyncFailure(err, batch)
				return err
			}
			batch.Conflicts = append(batch.Conflicts, item.ID)
			action.Done = true
			if err := s.preserveSyncConflict(p, remote, item.ID); err != nil {
				s.recordSyncFailure(err, batch)
				return err
			}
			s.apiWriteMu.Lock()
			s.fileSync.Pending = cloneSyncBatch(batch)
			if err := s.saveSyncLocked(); err != nil {
				s.apiWriteMu.Unlock()
				return err
			}
			s.apiWriteMu.Unlock()
			continue
		}
		action.Done = true
		batch.Common = append(batch.Common, item)
		s.apiWriteMu.Lock()
		s.fileSync.Pending = cloneSyncBatch(batch)
		s.fileSync.LastJob.Changed++
		if err := s.saveSyncLocked(); err != nil {
			s.apiWriteMu.Unlock()
			return err
		}
		s.apiWriteMu.Unlock()
	}
	for _, id := range batch.Conflicts {
		if err := s.preserveSyncConflict(p, remote, id); err != nil {
			s.recordSyncFailure(err, batch)
			return err
		}
	}
	// An initial identity adoption can conflict after planning. Never acknowledge it.
	conflicts := map[string]bool{}
	for _, id := range batch.Conflicts {
		conflicts[id] = true
	}
	common := map[string]syncItem{}
	for _, item := range batch.Common {
		if !conflicts[item.ID] {
			common[item.ID] = item
		}
	}
	batch.Common = nil
	for _, item := range common {
		batch.Common = append(batch.Common, item)
	}
	sort.Slice(batch.Common, func(i, j int) bool { return batch.Common[i].ID < batch.Common[j].ID })
	ack := syncAck{Batch: batch.ID, Peer: local.Node, Items: batch.Common}
	if !batch.AckRemote {
		if err := p.json("POST", "ack", ack, &map[string]bool{}); err != nil {
			s.recordSyncFailure(err, batch)
			return err
		}
		batch.AckRemote = true
	}
	s.apiWriteMu.Lock()
	if s.fileSync.Peers[remote.Node] == nil {
		s.fileSync.Peers[remote.Node] = map[string]syncItem{}
	}
	for _, item := range batch.Common {
		s.fileSync.Peers[remote.Node][item.ID] = item
	}
	s.fileSync.Applied["ack:"+batch.ID] = "done"
	localAck := ack
	localAck.Peer = remote.Node
	s.fileSync.Acks[batch.ID] = localAck
	batch.AckLocal = true
	s.fileSync.Pending = cloneSyncBatch(batch)
	err = s.saveSyncLocked()
	s.apiWriteMu.Unlock()
	if err != nil {
		return err
	}
	if cleanup {
		if err := p.json("POST", "cleanup", ack, &map[string]int{}); err != nil {
			s.recordSyncFailure(err, batch)
			return err
		}
	}
	s.apiWriteMu.Lock()
	versions := map[string]string{}
	for _, item := range batch.Common {
		versions[item.ID] = item.Revision
	}
	if cleanup {
		s.cleanupSyncTrashLocked(versions)
	}
	s.fileSync.Pending = nil
	if localRequest > s.fileSync.LocalSyncCompleted {
		s.fileSync.LocalSyncCompleted = localRequest
	}
	if interval, e := effectiveSyncInterval(s.fileSync); e == nil && interval > 0 {
		s.fileSync.LastPeriodic = utcNow()
	}
	err = s.saveSyncLocked()
	s.apiWriteMu.Unlock()
	if err != nil {
		return err
	}
	status := "complete"
	message := "本批次已对齐并确认"
	if len(batch.Conflicts) > 0 {
		status = "partial"
		message = "无冲突项已完成；冲突版本已保留，等待处理"
	}
	s.finishSyncJob(status, message, batch)
	return nil
}
func (s *Server) preserveSyncConflict(p *syncPeer, remote syncManifest, id string) error {
	for _, item := range remote.Items {
		if item.ID == id && !item.Deleted && item.Kind != "directory" {
			if err := s.copyBlobFromPeer(p, item); err != nil {
				return err
			}
			data, err := os.ReadFile(s.blobPath(item.Hash))
			if err != nil {
				return errors.New("冲突版本快照不可用")
			}
			folder := filepath.Join(s.contentDir, ".sync-conflicts", id+"-"+item.Revision)
			if err := os.MkdirAll(folder, 0700); err != nil {
				return errors.New("冲突目录不可用")
			}
			if info, err := os.Lstat(folder); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
				return errors.New("冲突目录不可用")
			}
			if err := atomicBytes(filepath.Join(folder, filepath.Base(item.Path)), data, 0600); err != nil {
				return errors.New("冲突版本保存失败")
			}
			return nil
		}
	}
	return nil
}
func (s *Server) finishSyncJob(status, message string, batch *syncBatch) {
	s.apiWriteMu.Lock()
	defer s.apiWriteMu.Unlock()
	if s.fileSync == nil {
		return
	}
	job := s.fileSync.LastJob
	job.Status = status
	job.Message = message
	job.Finished = utcNow()
	if batch != nil {
		job.ID = batch.ID
		job.Conflicts = batch.Conflicts
		job.ConflictPaths = nil
		for _, id := range batch.Conflicts {
			if path := batch.Paths[id]; path != "" {
				job.ConflictPaths = append(job.ConflictPaths, path)
			}
		}
		if status == "preview" {
			job.Preview = batch.Actions
		}
	}
	s.fileSync.LastJob = job
	if status == "complete" || status == "partial" {
		s.fileSync.RetryNotBefore = ""
		s.fileSync.RetrySync = false
		s.fileSync.RetryEnforced = false
		s.fileSync.LastJob.NextRetry = ""
	}
	if status == "complete" {
		s.fileSync.LastSuccess = job.Finished
	}
	if err := s.saveSyncLocked(); err == nil && status == "complete" {
		s.pruneSyncBlobsLocked(time.Now().Add(-7 * 24 * time.Hour))
	}
}
func (s *Server) saveSyncSettingsLocked(r *http.Request) error {
	zone := r.PostForm.Get("timezone")
	if _, err := time.LoadLocation(zone); err != nil {
		return errors.New("请输入有效的时区，如 Asia/Shanghai")
	}
	clock := r.PostForm.Get("time")
	enabled := r.PostForm.Get("enabled") == "on"
	if clock != "" {
		if _, err := time.Parse("15:04", clock); err != nil {
			return errors.New("请输入 HH:MM 时间")
		}
	}
	if enabled && (clock == "" || syncRole() != "nas") {
		return errors.New("NAS 夜间对齐需要指定时间")
	}
	morning := s.fileSync.MorningSchedule
	if r.PostForm.Has("morningTime") {
		morning = r.PostForm.Get("morningTime")
		if morning != "" {
			if _, err := time.Parse("15:04", morning); err != nil {
				return errors.New("请输入 HH:MM 开机后对齐时间")
			}
			if syncRole() != "nas" {
				return errors.New("开机后对齐仅在 NAS 节点运行")
			}
		}
	}
	var interval *int
	if value := r.PostForm.Get("intervalMinutes"); value != "" {
		minutes, err := strconv.Atoi(value)
		if err != nil || minutes < 0 || minutes > 1440 {
			return errors.New("周期对齐间隔须为 0 至 1440 分钟；0 表示关闭")
		}
		if syncRole() != "nas" && minutes > 0 {
			return errors.New("周期对齐仅在 NAS 节点运行")
		}
		interval = &minutes
	}
	if interval != nil {
		previous, err := effectiveSyncInterval(s.fileSync)
		if err != nil {
			return err
		}
		if previous != time.Duration(*interval)*time.Minute {
			s.fileSync.LastPeriodic = utcNow()
		}
		s.fileSync.PeriodicMinutes = interval
	}
	s.fileSync.Timezone = zone
	s.fileSync.Schedule = clock
	s.fileSync.Enabled = enabled
	if morning != s.fileSync.MorningSchedule {
		s.fileSync.MorningSchedule = morning
		s.fileSync.MorningAttemptDay = ""
		s.fileSync.LastMorning = ""
		// Newly enabling a time already passed today starts with tomorrow's job.
		loc, _ := time.LoadLocation(zone)
		now := time.Now().In(loc)
		if morning != "" && now.Format("15:04") >= morning {
			s.fileSync.LastMorning = now.Format("2006-01-02")
		}
	}
	return s.saveSyncLocked()
}
func (s *Server) renderSyncSettings(w http.ResponseWriter, r *http.Request) {
	s.apiWriteMu.Lock()
	if err := s.refreshSyncLocked(); err != nil {
		s.apiWriteMu.Unlock()
		http.Error(w, "挂载或状态文件不可用", 503)
		return
	}
	state := s.fileSync
	view := syncPageView{Role: state.Role, Status: state.LastJob.Status, Message: state.LastJob.Message, NextRetry: state.LastJob.NextRetry, LastSuccess: state.LastSuccess, Schedule: state.Schedule, Timezone: state.Timezone, Enabled: state.Enabled, Queued: state.LocalSyncRequested > state.LocalSyncCompleted, ConflictCount: len(state.LastJob.Conflicts), ConflictPaths: append([]string(nil), state.LastJob.ConflictPaths...)}
	view.MorningSchedule = state.MorningSchedule
	view.Status = syncStatusLabel(state.LastJob.Status)
	if state.Role == "nas" {
		view.Role = "NAS"
		view.CanSchedule = true
	} else {
		view.Role = "AWS"
	}
	loc, err := time.LoadLocation(state.Timezone)
	if err != nil {
		loc = readerLocation()
	}
	view.Timezone = loc.String()
	view.LastSuccess = syncDisplayTime(state.LastSuccess, loc)
	if state.LastJob.NextRetry != "" {
		view.NextRetry = syncDisplayTime(state.LastJob.NextRetry, loc)
	}
	if state.LastJob.Status != "running" {
		if next := nextSyncAttempt(state, time.Now()); !next.IsZero() {
			view.NextRun = next.In(loc).Format("2006-01-02 15:04:05")
		}
	}
	if interval, err := effectiveSyncInterval(state); err == nil {
		view.PeriodicMinutes = int(interval / time.Minute)
	}
	for _, action := range state.PendingActions() {
		if !action.Done {
			view.PendingCount++
		}
	}
	if state.Pending == nil {
		for _, item := range state.Items {
			known := false
			for _, baseline := range state.Peers {
				if old, ok := baseline[item.ID]; ok && old.Revision == item.Revision {
					known = true
				}
			}
			if !known {
				view.PendingCount++
			}
		}
	}
	for _, action := range state.LastJob.Preview {
		direction, operation := "上传", "新增或修改"
		if action.Target == "local" {
			direction = "下载"
		}
		if action.Command.Item.Deleted {
			operation = "删除"
		}
		view.Preview = append(view.Preview, syncPreviewView{direction, operation, action.Command.Item.Path})
	}
	s.apiWriteMu.Unlock()
	view.CSRF = csrfForPage(w, r)
	content, err := renderManagerFragment("sync", view)
	if err != nil {
		http.Error(w, "Template error", 500)
		return
	}
	s.renderFilePage(w, r, managerPageData{Title: "同步设置", HasContent: true, Content: content, CSRF: view.CSRF, CanManage: true, Return: "/manage/sync"})
}
