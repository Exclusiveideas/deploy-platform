package deploy

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"deploy-platform/internal/store"
)

// ErrCantRollBack explains why a version can't be brought back.
var ErrCantRollBack = errors.New("this version can't be brought back")

// RollBack runs an older version's image again, as a new version. There's
// nothing to build, so it takes seconds.
func (d *Deployer) RollBack(ctx context.Context, p store.Project, to store.Version) error {
	if to.ProjectID != p.ID || to.Image == "" || (to.State != store.Old && to.State != store.Crashed) {
		return ErrCantRollBack
	}
	return d.bringBack(ctx, p, to, store.Old, "")
}

func (d *Deployer) bringBack(ctx context.Context, p store.Project, to store.Version, oldState, oldReason string) error {
	message := to.Message
	if strings.HasPrefix(message, "Back to version ") { // don't pile up prefixes
		_, message, _ = strings.Cut(message, ": ")
	}
	v, err := d.Store.AddVersion(ctx, store.Version{ProjectID: p.ID, Commit: to.Commit, State: store.Starting, Image: to.Image,
		Message: fmt.Sprintf("Back to version %d: %s", to.Number, message)})
	if err != nil {
		return err
	}
	if err := d.switchTo(ctx, p, &v, oldState, oldReason); err != nil {
		v.State, v.Reason = store.Failed, err.Error()
		d.say(ctx, v, v.Reason)
		return errors.Join(err, d.Docker.Remove(ctx, v.Container), d.Store.Save(ctx, v))
	}
	return nil
}

// Recover runs once when we start. It restarts live apps that stopped with the
// server, and puts versions that were cut short back in the queue.
func (d *Deployer) Recover(ctx context.Context) error {
	d.init()
	for _, state := range []string{store.Building, store.Starting} {
		cut, err := d.Store.InState(ctx, state)
		if err != nil {
			return err
		}
		for _, v := range cut {
			if err := d.Docker.Remove(ctx, v.Container); err != nil {
				return err
			}
			v.State, v.Container, v.Address = store.Waiting, "", ""
			d.say(ctx, v, "The server restarted, so I'm starting this version again")
			if err := d.Store.Save(ctx, v); err != nil {
				return err
			}
		}
	}
	left, err := d.Store.Leftovers(ctx)
	if err != nil {
		return err
	}
	for _, v := range left {
		d.cleanUp(ctx, v)
	}
	live, err := d.Store.InState(ctx, store.Live)
	if err != nil {
		return err
	}
	// Give the apps a moment to answer before we open the front door. One that
	// can't start only delays us: Watch will deal with it.
	patient, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var all sync.WaitGroup
	for _, v := range live {
		p, err := d.Store.ProjectByID(ctx, v.ProjectID)
		if err != nil {
			return err
		}
		if d.Docker.Running(ctx, v.Container) {
			continue
		}
		all.Go(func() {
			err := d.startAgain(ctx, p, &v)
			if err == nil {
				err = d.waitUntilHealthy(patient, p, v)
			}
			if err != nil {
				d.Log.Error("start app again", "project", p.Name, "error", err)
			}
		})
	}
	all.Wait()
	return d.Changed(ctx)
}

func (d *Deployer) startAgain(ctx context.Context, p store.Project, v *store.Version) error {
	if err := d.Docker.Restart(ctx, v.Container); err != nil {
		return err
	}
	address, err := d.Docker.Address(ctx, v.Container, p.Port)
	if err != nil {
		return err
	}
	if err := d.Store.SetAddress(ctx, v.ID, address); err != nil {
		return err
	}
	v.Address = address
	return d.Changed(ctx)
}

// strikes is how many checks in a row an app may miss before we act.
const strikes = 3

// Watch checks every live app until ctx is cancelled. An app that stops
// answering soon after going live is rolled back. One that ran well for a while
// is restarted first, because the code probably isn't to blame.
func (d *Deployer) Watch(ctx context.Context) {
	missed := map[int64]int{} // by version
	tick := time.NewTicker(d.CheckEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		live, err := d.Store.InState(ctx, store.Live)
		if err != nil {
			d.Log.Error("look for live apps", "error", err)
			continue
		}
		for _, v := range live {
			p, err := d.Store.ProjectByID(ctx, v.ProjectID)
			if err != nil {
				continue // it was just deleted
			}
			problem := Healthy(ctx, v.Address, p.HealthPath)
			if problem == nil {
				delete(missed, v.ID)
				continue
			}
			if ctx.Err() != nil {
				return
			}
			missed[v.ID]++
			if missed[v.ID]%strikes == 0 {
				d.rescue(ctx, p, v, missed[v.ID] == strikes, problem)
			}
		}
	}
}

func (d *Deployer) rescue(ctx context.Context, p store.Project, v store.Version, first bool, problem error) {
	if now, err := d.Store.ProjectByID(ctx, p.ID); err != nil || now.Live != v.ID {
		return // someone changed the live version while we were checking
	}
	d.say(ctx, v, "Stopped answering: "+problem.Error())
	if first {
		d.sayOutput(ctx, v)
	}
	isNew := time.Since(time.Unix(v.LiveAt, 0)) < d.NewFor
	good, err := d.Store.LastGood(ctx, p.ID, v.Image)
	if err == nil && (isNew || !first) {
		d.say(ctx, v, fmt.Sprintf("Going back to version %d", good.Number))
		if err = d.bringBack(ctx, p, good, store.Crashed, "Stopped answering: "+problem.Error()); err == nil {
			return
		}
		d.Log.Error("roll back", "project", p.Name, "error", err)
	}
	d.say(ctx, v, "Restarting the app")
	if err := d.startAgain(ctx, p, &v); err != nil {
		d.say(ctx, v, "It didn't restart: "+err.Error())
	}
}

// ErrBuilding means a project can't be deleted yet.
var ErrBuilding = errors.New("wait for the build to finish first")

// Delete takes a project and its previews offline, and removes everything that
// belongs to them.
func (d *Deployer) Delete(ctx context.Context, p store.Project) error {
	if p.Pull == 0 {
		previews, err := d.Store.Previews(ctx, p.ID)
		if err != nil {
			return err
		}
		for _, one := range previews {
			if err := d.Delete(ctx, one); err != nil {
				return err
			}
		}
	}
	d.goingLive.Lock()
	defer d.goingLive.Unlock()
	list, err := d.Store.Recent(ctx, p.ID, 1000)
	if err != nil {
		return err
	}
	for _, v := range list {
		if v.State == store.Building {
			return ErrBuilding
		}
	}
	if err := d.Store.DeleteProject(ctx, p.ID); err != nil {
		return err
	}
	if err := d.Changed(ctx); err != nil {
		return err
	}
	var problems []error
	for _, v := range list {
		problems = append(problems, d.Docker.Remove(ctx, v.Container))
		if v.Image != "" {
			_ = d.Docker.RemoveImage(ctx, v.Image)
		}
	}
	return errors.Join(append(problems, d.Docker.RemoveStorage(ctx, storage(p)))...)
}
