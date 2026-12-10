package jsvm

import (
	"database/sql"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"

	validation "ganigeorgiev.com/pocketbase/ozzo-validation/v4"
	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/cron"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/routine"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
	"github.com/dop251/goja"
)

const (
	cronScriptsParamKey  = "cronScripts" // the _params row id
	cronScriptMaxLength  = 100_000
	cronScriptSystemJobs = "__pb" // reserved job id prefix
)

var cronScriptIdRegex = regexp.MustCompile(`^[\w\-]{1,100}$`)

// cronScript is a user defined cron job managed from the Superuser UI.
type cronScript struct {
	Id         string `json:"id"`
	Expression string `json:"expression"`
	Script     string `json:"script"`
	Enabled    bool   `json:"enabled"`
}

// compile wraps the script in a function (to allow top-level return) without changing its line numbers.
func (s cronScript) compile() (*goja.Program, error) {
	return goja.Compile(s.Id, "(function(){"+s.Script+"\n})()", true)
}

func (s cronScript) validate() error {
	errs := validation.Errors{}

	if !cronScriptIdRegex.MatchString(s.Id) || strings.HasPrefix(s.Id, cronScriptSystemJobs) {
		errs["id"] = validation.NewError("validation_invalid_cron_id", "Must contain only letters, digits, _ or - and cannot start with "+cronScriptSystemJobs+".")
	}

	if _, err := cron.NewSchedule(s.Expression); err != nil {
		errs["expression"] = validation.NewError("validation_invalid_cron_expression", "Invalid cron expression: "+err.Error())
	}

	if strings.TrimSpace(s.Script) == "" {
		errs["script"] = validation.ErrRequired
	} else if len(s.Script) > cronScriptMaxLength {
		errs["script"] = validation.NewError("validation_cron_script_too_long", "The script is too long.")
	} else if _, err := s.compile(); err != nil {
		errs["script"] = validation.NewError("validation_invalid_cron_script", err.Error())
	}

	return errs.Filter()
}

// cronScriptJob holds the runtime state of a registered cron script.
type cronScriptJob struct {
	vm        *goja.Runtime // non-nil while the script is running
	lastRun   types.DateTime
	lastError string
}

// cronScripts manages the cron scripts stored in the db.
type cronScripts struct {
	app   core.App
	newVM func() *goja.Runtime

	mu   sync.Mutex
	jobs map[string]*cronScriptJob // registered scripts by their job id
}

// registerCronScripts loads the stored cron scripts and registers their CRUD api.
func (p *plugin) registerCronScripts(binds func(vm *goja.Runtime)) {
	c := &cronScripts{
		app:  p.app,
		jobs: map[string]*cronScriptJob{},
		newVM: func() *goja.Runtime {
			vm := goja.New()
			binds(vm)
			// the scripts are editable from the web so don't allow
			// a leaked superuser token to turn into a server shell
			vm.GlobalObject().Delete("$os")
			return vm
		},
	}

	p.app.OnServe().BindFunc(func(e *core.ServeEvent) error {
		// log only to not prevent the app from starting
		if err := c.init(); err != nil {
			e.App.Logger().Error("Failed to load the cron scripts", slog.String("error", err.Error()))
		}

		g := e.Router.Group("/api/cron-scripts").Bind(apis.RequireSuperuserAuth())
		g.GET("", c.apiList)
		g.POST("", c.apiCreate)
		g.PUT("/{id}", c.apiUpdate)
		g.DELETE("/{id}", c.apiDelete)

		return e.Next()
	})
}

func (c *cronScripts) init() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	scripts, err := c.load()
	if err != nil {
		return err
	}

	var errs []error
	for _, s := range scripts {
		if c.isTaken(s.Id) {
			errs = append(errs, errors.New(s.Id+": another cron job with the same id already exists"))
			continue
		}
		errs = append(errs, c.register(s))
	}

	return errors.Join(errs...)
}

func (c *cronScripts) load() ([]cronScript, error) {
	param := &core.Param{}
	err := c.app.ModelQuery(param).Model(cronScriptsParamKey, param)
	if errors.Is(err, sql.ErrNoRows) {
		return []cronScript{}, nil
	}
	if err != nil {
		return nil, err
	}

	scripts := []cronScript{}
	return scripts, json.Unmarshal(param.Value, &scripts)
}

func (c *cronScripts) save(scripts []cronScript) error {
	raw, err := json.Marshal(scripts)
	if err != nil {
		return err
	}

	param := &core.Param{}
	err = c.app.ModelQuery(param).Model(cronScriptsParamKey, param)
	if errors.Is(err, sql.ErrNoRows) {
		param.Id = cronScriptsParamKey
		param.Created = types.NowDateTime()
	} else if err != nil {
		return err
	}

	param.Updated = types.NowDateTime()
	param.Value = raw

	return c.app.Save(param)
}

// isTaken reports whether there is a cron job with the same id that isn't managed by c.
func (c *cronScripts) isTaken(id string) bool {
	return c.jobs[id] == nil && slices.ContainsFunc(c.app.Cron().Jobs(), func(j *cron.Job) bool {
		return j.Id() == id
	})
}

// register (re)schedules the script (or unschedules it if disabled).
func (c *cronScripts) register(s cronScript) error {
	if !s.Enabled {
		c.unregister(s.Id)
		return nil
	}

	program, err := s.compile()
	if err != nil {
		return err
	}

	job := c.jobs[s.Id]
	if job == nil {
		job = &cronScriptJob{}
	}

	if err := c.app.Cron().Add(s.Id, s.Expression, func() { c.run(s.Id, job, program) }); err != nil {
		return err
	}

	c.jobs[s.Id] = job

	return nil
}

// unregister unschedules the script and interrupts it in case it is currently running.
func (c *cronScripts) unregister(id string) {
	job := c.jobs[id]
	if job == nil {
		return
	}

	c.app.Cron().Remove(id)
	delete(c.jobs, id)

	if job.vm != nil {
		job.vm.Interrupt("the cron script was disabled or deleted")
	}
}

func (c *cronScripts) run(id string, job *cronScriptJob, program *goja.Program) {
	vm := c.newVM()

	c.mu.Lock()
	if job.vm != nil {
		c.mu.Unlock()
		c.app.Logger().Warn("[cronScript] skipped because the previous run hasn't finished yet", slog.String("jobId", id))
		return
	}
	job.vm = vm
	job.lastRun = types.NowDateTime()
	c.mu.Unlock()

	err := routine.SafeWrap(func() error {
		res, err := vm.RunProgram(program)
		if err != nil {
			return normalizeException(err)
		}
		return checkGojaValueForError(c.app, res)
	})()

	c.mu.Lock()
	job.vm = nil
	job.lastError = ""
	if err != nil {
		job.lastError = err.Error()
	}
	c.mu.Unlock()

	if err != nil {
		c.app.Logger().Error(
			"[cronScript] failed to execute cron script",
			slog.String("jobId", id),
			slog.String("error", err.Error()),
		)
	}
}

// -------------------------------------------------------------------

func (c *cronScripts) apiList(e *core.RequestEvent) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	scripts, err := c.load()
	if err != nil {
		return e.InternalServerError("Failed to load the cron scripts.", err)
	}

	type item struct {
		cronScript
		LastRun   string `json:"lastRun"`
		LastError string `json:"lastError"`
		Running   bool   `json:"running"`
	}

	result := make([]item, len(scripts))
	for i, s := range scripts {
		result[i].cronScript = s
		if job := c.jobs[s.Id]; job != nil {
			result[i].LastRun = job.lastRun.String()
			result[i].LastError = job.lastError
			result[i].Running = job.vm != nil
		}
	}

	return e.JSON(http.StatusOK, result)
}

func (c *cronScripts) apiCreate(e *core.RequestEvent) error {
	return c.upsert(e, "")
}

func (c *cronScripts) apiUpdate(e *core.RequestEvent) error {
	return c.upsert(e, e.Request.PathValue("id"))
}

// upsert creates a new cron script or replaces the one with the specified id (if not empty).
func (c *cronScripts) upsert(e *core.RequestEvent, id string) error {
	form := cronScript{}
	if err := e.BindBody(&form); err != nil {
		return e.BadRequestError("An error occurred while loading the submitted data.", err)
	}
	if id != "" {
		form.Id = id // renaming is not supported
	}

	if err := form.validate(); err != nil {
		return e.BadRequestError("An error occurred while validating the submitted data.", err)
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	scripts, err := c.load()
	if err != nil {
		return e.InternalServerError("Failed to load the cron scripts.", err)
	}

	i := slices.IndexFunc(scripts, func(s cronScript) bool { return s.Id == form.Id })

	if id != "" && i < 0 {
		return e.NotFoundError("Missing cron script.", nil)
	}

	if (id == "" && i >= 0) || c.isTaken(form.Id) {
		return e.BadRequestError("An error occurred while validating the submitted data.", validation.Errors{
			"id": validation.NewError("validation_not_unique", "Another cron job with the same id already exists."),
		})
	}

	if i >= 0 {
		scripts[i] = form
	} else {
		scripts = append(scripts, form)
	}

	if err := c.save(scripts); err != nil {
		return e.BadRequestError("Failed to save the cron script.", err)
	}

	if err := c.register(form); err != nil {
		return e.InternalServerError("Failed to register the cron script.", err)
	}

	return e.JSON(http.StatusOK, form)
}

func (c *cronScripts) apiDelete(e *core.RequestEvent) error {
	id := e.Request.PathValue("id")

	c.mu.Lock()
	defer c.mu.Unlock()

	scripts, err := c.load()
	if err != nil {
		return e.InternalServerError("Failed to load the cron scripts.", err)
	}

	total := len(scripts)
	scripts = slices.DeleteFunc(scripts, func(s cronScript) bool { return s.Id == id })
	if len(scripts) == total {
		return e.NotFoundError("Missing cron script.", nil)
	}

	if err := c.save(scripts); err != nil {
		return e.BadRequestError("Failed to delete the cron script.", err)
	}

	c.unregister(id)

	return e.NoContent(http.StatusNoContent)
}
