import { openCronScriptModal } from "./cronScriptModal";

export function cronsList(propsArg = {}) {
    const props = store({
        reset: null,
    });

    const watchers = app.utils.extendStore(props, propsArg);

    const data = store({
        isLoading: false,
        isRunning: {},
        crons: [],
        canManage: false,
    });

    async function loadCrons() {
        data.isLoading = true;

        try {
            const [crons, scripts] = await Promise.all([
                app.pb.crons.getFullList(),
                app.pb.send("/api/cron-scripts", { method: "GET", requestKey: "cronScripts" }).catch((err) => {
                    if (err.status == 404) {
                        return null; // started without the jsvm plugin
                    }
                    throw err;
                }),
            ]);

            data.canManage = !!scripts;

            // attach the scripts to their jobs and prepend the disabled ones
            data.crons = (scripts || [])
                .filter((s) => !crons.some((c) => c.id == s.id))
                .concat(crons)
                .map((c) => ({
                    id: c.id,
                    expression: c.expression,
                    script: scripts?.find((s) => s.id == c.id) || null,
                }));
            data.isLoading = false;
        } catch (err) {
            if (!err.isAbort) {
                app.checkApiError(err);
                data.isLoading = false;
            }
        }
    }

    async function runCron(jobId) {
        if (!jobId || data.isRunning[jobId]) {
            return;
        }

        data.isRunning[jobId] = true;

        try {
            await app.pb.crons.run(jobId);
            app.toasts.success(`Successfully triggered "${jobId}".`);
            data.isRunning[jobId] = false;
            setTimeout(loadCrons, 1000); // show the run result
        } catch (err) {
            if (!err.isAbort) {
                app.checkApiError(err);
                data.isRunning[jobId] = false;
            }
        }
    }

    async function deleteScript(id) {
        try {
            await app.pb.send("/api/cron-scripts/" + encodeURIComponent(id), { method: "DELETE" });
            app.toasts.success(`Successfully deleted "${id}".`);
            loadCrons();
        } catch (err) {
            app.checkApiError(err);
        }
    }

    return t.div(
        {
            pbEvent: "cronsList",
            className: "list",
            onmount: () => {
                watchers.push(
                    watch(() => props.reset, () => {
                        loadCrons();
                    }),
                );
            },
            onunmount: () => {
                watchers.forEach((w) => w?.unwatch());
            },
        },
        () => {
            if (!data.isLoading || data.crons.length) {
                return;
            }

            const skeletons = [];
            for (let i = 0; i < 4; i++) {
                skeletons.push(
                    t.div({ rid: "skeleton_" + i, className: "list-item" }, t.div({ className: "skeleton-loader" })),
                );
            }
            return skeletons;
        },
        t.div(
            {
                hidden: () => data.isLoading || data.crons.length,
                className: "list-item",
            },
            t.div({ className: "content block txt-hint" }, "No registered crons found."),
        ),
        () => {
            return data.crons.map((cron) => {
                return t.div(
                    { className: () => `list-item ${data.isLoading ? "faded" : ""}` },
                    t.div(
                        { className: "content" },
                        t.span({
                            className: "cron-id txt-code txt-ellipsis",
                            title: () => cron.id,
                            textContent: () => cron.id,
                        }),
                        () => {
                            const script = cron.script;
                            if (!script) {
                                return;
                            }
                            if (!script.enabled) {
                                return t.span({ className: "label" }, "Disabled");
                            }
                            if (script.running) {
                                return t.span({ className: "label info" }, "Running");
                            }
                            if (script.lastError) {
                                return t.span(
                                    {
                                        className: "label danger",
                                        ariaDescription: app.attrs.tooltip(script.lastError),
                                    },
                                    "Error",
                                );
                            }
                            if (script.lastRun) {
                                return t.span(
                                    {
                                        className: "label success",
                                        ariaDescription: app.attrs.tooltip(
                                            "Last run " + app.utils.toLocalDatetime(script.lastRun),
                                        ),
                                    },
                                    "OK",
                                );
                            }
                        },
                    ),
                    t.small({ className: "cron-expression txt-hint txt-nowrap txt-code" }, () => cron.expression),
                    t.nav(
                        { hidden: () => data.isLoading, className: "actions" },
                        t.button(
                            {
                                type: "button",
                                hidden: () => cron.script && !cron.script.enabled,
                                ariaLabel: app.attrs.tooltip("Run"),
                                className: () =>
                                    `btn sm circle secondary transparent ${data.isRunning[cron.id] ? "loading" : ""}`,
                                disabled: () => data.isRunning[cron.id],
                                onclick: () => runCron(cron.id),
                            },
                            t.i({ className: "ri-play-large-line", ariaHidden: true }),
                        ),
                        () => {
                            if (!cron.script) {
                                return;
                            }
                            return [
                                t.button(
                                    {
                                        type: "button",
                                        className: "btn sm circle secondary transparent",
                                        ariaLabel: app.attrs.tooltip("Edit"),
                                        onclick: () => openCronScriptModal(cron.script, loadCrons),
                                    },
                                    t.i({ className: "ri-pencil-line", ariaHidden: true }),
                                ),
                                t.button(
                                    {
                                        type: "button",
                                        className: "btn sm circle secondary transparent",
                                        ariaLabel: app.attrs.tooltip("Delete"),
                                        onclick: () => {
                                            app.modals.confirm(
                                                `Do you really want to delete cron "${cron.id}"?`,
                                                () => deleteScript(cron.id),
                                            );
                                        },
                                    },
                                    t.i({ className: "ri-delete-bin-7-line", ariaHidden: true }),
                                ),
                            ];
                        },
                    ),
                );
            });
        },
        t.div(
            { hidden: () => !data.canManage, className: "list-item" },
            t.button(
                {
                    type: "button",
                    className: "btn secondary block",
                    onclick: () => openCronScriptModal(null, loadCrons),
                },
                t.i({ className: "ri-add-line", ariaHidden: true }),
                t.span({ className: "txt" }, "New cron"),
            ),
        ),
    );
}
