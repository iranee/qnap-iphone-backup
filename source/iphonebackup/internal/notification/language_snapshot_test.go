package notification

import (
	"sync"
	"testing"
	"time"
)

type languageQueueRecorder struct {
	entered  chan struct{}
	release  chan struct{}
	messages chan Message
	once     sync.Once
}

func (r *languageQueueRecorder) Send(message *Message) error {
	r.once.Do(func() { close(r.entered); <-r.release })
	r.messages <- CloneMessage(*message)
	return nil
}
func (*languageQueueRecorder) GetName() string { return "language_queue_recorder" }
func (*languageQueueRecorder) IsEnabled() bool { return true }
func (*languageQueueRecorder) Validate() error { return nil }

func TestSetLanguagePreservesQueuedSnapshots(t *testing.T) {
	manager := NewManager(Options{WorkerCount: 1, QueueSize: 4, Logf: func(string, ...any) {}})
	recorder := &languageQueueRecorder{entered: make(chan struct{}), release: make(chan struct{}), messages: make(chan Message, 3)}
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(recorder.release) }) }
	defer manager.Close()
	defer release()
	if err := manager.AddNotifier(recorder); err != nil {
		t.Fatal(err)
	}
	manager.SetRules(map[string][]string{string(BackupStart): {recorder.GetName()}})
	custom := "用户原文 ${device_name}: ${content}"
	if err := manager.SetTemplates(map[string]string{string(BackupStart): custom}); err != nil {
		t.Fatal(err)
	}
	manager.SendBackupStart("first", "1")
	select {
	case <-recorder.entered:
	case <-time.After(time.Second):
		t.Fatal("worker did not enter recorder")
	}
	manager.SendBackupStart("queued", "2")
	if err := manager.SetLanguage("en"); err != nil {
		t.Fatal(err)
	}
	if err := manager.SetLanguage("fr"); err == nil {
		t.Fatal("invalid language accepted")
	}
	manager.SendBackupStart("new", "3")
	release()
	for i, want := range []string{"zh-CN", "zh-CN", "en"} {
		select {
		case message := <-recorder.messages:
			if message.Locale != want {
				t.Fatalf("message %d locale=%q want %q", i, message.Locale, want)
			}
			original := Message{Type: BackupStart, EventCode: string(BackupStart), DeviceName: message.DeviceName, DeviceUDID: message.DeviceUDID}
			expected := localizeMessage(original, want)
			if message.Content != "用户原文 "+message.DeviceName+": "+expected.Content {
				t.Fatalf("message %d template/snapshot changed: %+v", i, message)
			}
		case <-time.After(time.Second):
			t.Fatal("queued delivery did not complete")
		}
	}
	if got := manager.Templates()[string(BackupStart)]; got != custom {
		t.Fatalf("custom template changed: %q", got)
	}
}

func TestSetLanguageConcurrentSnapshots(t *testing.T) {
	manager := NewManager(Options{Logf: func(string, ...any) {}})
	defer manager.Close()
	var workers sync.WaitGroup
	for i := 0; i < 4; i++ {
		workers.Add(1)
		go func(i int) {
			defer workers.Done()
			for j := 0; j < 200; j++ {
				language := "en"
				if (i+j)%2 == 0 {
					language = "zh-CN"
				}
				if err := manager.SetLanguage(language); err != nil {
					t.Error(err)
				}
				_, snapshot := manager.deliveryTargets(&Message{Type: BackupStart, EventCode: string(BackupStart)})
				if snapshot.Locale != "en" && snapshot.Locale != "zh-CN" {
					t.Errorf("invalid snapshot locale: %q", snapshot.Locale)
				}
				manager.SendBackupOutcome(BackupOutcome{Execution: "succeeded"}, "device", "udid")
			}
		}(i)
	}
	workers.Wait()
}
