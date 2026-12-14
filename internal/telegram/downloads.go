package telegram

import "Saveit/internal/jobs"

// Downloads is the slice of the job manager the bot drives. It is an
// interface so tests can script a job's progress without running yt-dlp.
type Downloads interface {
	// Start begins a download. A zero clip fetches the whole file; otherwise
	// only the clip range is downloaded.
	Start(url, format, title string, clip jobs.Clip) (jobID string)
	// Poll also keeps the job alive: unpolled jobs are cancelled as abandoned.
	Poll(jobID string) (Download, bool)
	// Cancel withdraws this chat's interest. The job only stops if no web
	// user is waiting on the same url+format+clip.
	Cancel(jobID string)
}

type Download struct {
	jobs.Snapshot
	Path string // set once Status is done
	Name string // filename to offer, e.g. "Title.mp4"
}

// Jobs adapts *jobs.Manager to Downloads.
func Jobs(m *jobs.Manager) Downloads { return managerDownloads{m} }

type managerDownloads struct{ m *jobs.Manager }

func (d managerDownloads) Start(url, format, title string, clip jobs.Clip) string {
	return d.m.StartClip(url, format, title, clip).ID
}

func (d managerDownloads) Poll(id string) (Download, bool) {
	j, ok := d.m.Get(id)
	if !ok {
		return Download{}, false
	}
	dl := Download{Snapshot: j.Snapshot()}
	if dl.Status == jobs.StatusDone {
		var ready bool
		if dl.Path, dl.Name, ready = j.File(); !ready {
			return Download{}, false
		}
	}
	return dl, true
}

func (d managerDownloads) Cancel(id string) { d.m.Cancel(id) }
