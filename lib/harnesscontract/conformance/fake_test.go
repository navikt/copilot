package conformance

import (
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/navikt/copilot/lib/harnesscontract/fakeadapter"
)

type fakeInstance struct {
	a      *fakeadapter.Adapter
	srv    *httptest.Server
	once   sync.Once
	exited chan int
}

func (f *fakeInstance) BaseURL() string { return f.srv.URL }

// Terminate models SIGTERM: cancel, terminal, exit 0. The server keeps
// serving until Close, as a process keeps its listener until exit.
func (f *fakeInstance) Terminate() {
	go f.once.Do(func() {
		f.a.Terminate()
		close(f.exited) // exit code 0: a closed channel yields 0 to every reader
	})
}

func (f *fakeInstance) Exited() <-chan int { return f.exited }

func (f *fakeInstance) Close() {
	f.srv.CloseClientConnections()
	f.srv.Close()
}

func launchFake(env map[string]string) (Instance, error) {
	a, err := fakeadapter.New(env)
	if err != nil {
		return nil, err
	}
	return &fakeInstance{a: a, srv: httptest.NewServer(a.Handler()), exited: make(chan int, 1)}, nil
}

func TestSuiteAAgainstFakeAdapter(t *testing.T) {
	SuiteA(t, launchFake)
}
