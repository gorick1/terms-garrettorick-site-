package web

import (
	"net/http"

	"github.com/gorick1/sipdeck/internal/auth"
	"github.com/gorick1/sipdeck/internal/store"
)

// Mask is shown instead of secrets. It contains non-ASCII characters, so it
// can never be a valid secret; sending it back means "unchanged".
const Mask = "••••••••"

type entity interface {
	GetID() string
	SetID(string)
}

type crudOpts[T any] struct {
	// prepare fills defaults / carries secrets over. old is nil on create.
	prepare func(st *store.State, item *T, old *T) error
	// present masks secrets before the item is sent to the browser.
	present func(item T) T
	// onDelete removes references to the deleted item (cascade).
	onDelete func(st *store.State, id string)
	// dirty: whether changes affect the Asterisk configuration.
	dirty bool
}

// crud registers list/create/update/delete endpoints for a slice in State.
func crud[T any, PT interface {
	*T
	entity
}](s *Server, name string, list func(*store.State) *[]T, o crudOpts[T]) {
	present := func(items []T) []T {
		out := make([]T, len(items))
		for i, it := range items {
			if o.present != nil {
				it = o.present(it)
			}
			out[i] = it
		}
		return out
	}
	s.mux.HandleFunc("GET /api/"+name, s.authed(func(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
		var out []T
		s.Store.Read(func(st *store.State) { out = present(*list(st)) })
		jsonOut(w, http.StatusOK, out)
	}))
	s.mux.HandleFunc("POST /api/"+name, s.authed(func(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
		var item T
		if !readJSON(w, r, &item) {
			return
		}
		PT(&item).SetID(store.NewID())
		err := s.Store.Update(o.dirty, func(st *store.State) error {
			if o.prepare != nil {
				if err := o.prepare(st, &item, nil); err != nil {
					return err
				}
			}
			l := list(st)
			if len(*l) >= 2000 {
				return &store.ValidationError{Msg: "too many items"}
			}
			*l = append(*l, item)
			return nil
		})
		if err != nil {
			s.fail(w, err)
			return
		}
		if o.present != nil {
			item = o.present(item)
		}
		jsonOut(w, http.StatusCreated, item)
	}))
	s.mux.HandleFunc("PUT /api/"+name+"/{id}", s.authed(func(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
		id := r.PathValue("id")
		if !store.ValidID(id) {
			jsonErr(w, http.StatusNotFound, "not found")
			return
		}
		var item T
		if !readJSON(w, r, &item) {
			return
		}
		PT(&item).SetID(id)
		err := s.Store.Update(o.dirty, func(st *store.State) error {
			l := list(st)
			for i := range *l {
				if PT(&(*l)[i]).GetID() == id {
					old := (*l)[i]
					if o.prepare != nil {
						if err := o.prepare(st, &item, &old); err != nil {
							return err
						}
					}
					(*l)[i] = item
					return nil
				}
			}
			return errNotFound
		})
		if err != nil {
			s.fail(w, err)
			return
		}
		if o.present != nil {
			item = o.present(item)
		}
		jsonOut(w, http.StatusOK, item)
	}))
	s.mux.HandleFunc("DELETE /api/"+name+"/{id}", s.authed(func(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
		id := r.PathValue("id")
		err := s.Store.Update(o.dirty, func(st *store.State) error {
			l := list(st)
			for i := range *l {
				if PT(&(*l)[i]).GetID() == id {
					*l = append((*l)[:i], (*l)[i+1:]...)
					if o.onDelete != nil {
						o.onDelete(st, id)
					}
					return nil
				}
			}
			return errNotFound
		})
		if err != nil {
			s.fail(w, err)
			return
		}
		jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
	}))
}
