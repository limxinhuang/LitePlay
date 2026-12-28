package movehost

import (
	"sync"
)

// Runner 管理宿主管道接入循环与优雅停止。当前用户模式（Ctrl+C）
// 与 SCM 服务模式（Stop/Shutdown）共用同一停止路径：先拒绝新请求，
// 再取消在途任务（停在分块或单文件边界），等待退出后释放独占锁。
type Runner struct {
	Host *Host
	Pipe *PipeServer

	mu      sync.Mutex
	stopped bool
	wg      sync.WaitGroup
	done    chan struct{}
}

func NewRunner(h *Host, p *PipeServer) *Runner {
	return &Runner{Host: h, Pipe: p, done: make(chan struct{})}
}

// Start 启动接入循环。每个获准连接由独立协程处理；未获准 SID 在
// 管道层即被断开。停止后 Accept 返回错误，循环退出。
func (r *Runner) Start() {
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		for {
			conn, caller, err := r.Pipe.Accept()
			if err != nil {
				r.mu.Lock()
				stopped := r.stopped
				r.mu.Unlock()
				if stopped {
					return
				}
				continue
			}
			r.mu.Lock()
			stopped := r.stopped
			r.mu.Unlock()
			if stopped {
				conn.Close()
				return
			}
			r.wg.Add(1)
			go func() {
				defer r.wg.Done()
				r.Host.Serve(conn, caller)
			}()
		}
	}()
}

// Stop 关闭管道与宿主，等待所有连接与任务退出。
func (r *Runner) Stop() {
	r.mu.Lock()
	if r.stopped {
		r.mu.Unlock()
		return
	}
	r.stopped = true
	r.mu.Unlock()
	r.Pipe.Close()
	r.Host.Close()
	r.wg.Wait()
	close(r.done)
}

// Done 在完全停止后关闭。
func (r *Runner) Done() <-chan struct{} { return r.done }
