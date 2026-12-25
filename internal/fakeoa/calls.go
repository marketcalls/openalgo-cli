package fakeoa

// statusSuccess is the status field of every reply that is not an error.
const statusSuccess = "success"

// call answers one path. The request has passed its schema and the key is right.
// The lock is held.
type call func(s *Server, body object) reply

// calls are the paths that have a file of their own. They come before those in
// Server.handle.
var calls = map[string]call{}

// addCall adds a path, or replaces one of Server.handle. Use it in init, so that
// each file with calls stands by itself.
func addCall(path string, fields schema, answer call) {
	schemas[path] = fields
	calls[path] = answer
}

// Refuse makes every request to a path fail from now on, as when the broker does
// not have it. Status 0 ends that. The path is written as for Inject.
func (s *Server) Refuse(path string, status int, message string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if status == 0 {
		delete(s.books.refusals, path)
		return
	}
	if s.books.refusals == nil {
		s.books.refusals = map[string]refusal{}
	}
	s.books.refusals[path] = refusal{status, message}
}

type refusal struct {
	status  int
	message string
}

// called answers a path that is refused or has a file of its own. The lock is
// held.
func (s *Server) called(path string, body object) (answer reply, done bool) {
	if refused, there := s.books.refusals[path]; there {
		return failure(refused.status, refused.message), true
	}
	if answer, there := calls[path]; there {
		return answer(s, body), true
	}
	return reply{}, false
}
