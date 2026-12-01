const copy = value => JSON.parse(JSON.stringify(value));
const required = (value, label, limit = 32000) => {
  if (typeof value !== 'string' || !value.trim() || value.length > limit) throw new Error(`Invalid ${label}.`);
  return value.trim();
};
const fail = (code, message) => { const error = new Error(message); error.code = code; throw error; };

const refusalCopy = {
  missing: ['directory_missing', 'This folder cannot be found. Choose an existing project folder.'],
  'not-directory': ['directory_not_directory', 'This path is not a folder. Choose a project folder.'],
  root: ['directory_root', 'A drive root cannot be a Project folder. Choose a specific project folder.'],
  home: ['directory_home', 'Your home folder cannot be a Project folder. Choose a specific project folder inside it.'],
  'system-data': ['directory_system_data', 'System configuration folders cannot be Project folders. Choose your project folder.'],
  'app-data': ['directory_app_data', 'This is the desktop application’s own data folder and cannot be a Project folder. Choose your project folder.'],
};

function directoryRefusal(reason) {
  return refusalCopy[reason] || ['directory_refused', 'This directory cannot host a Project. Choose another folder.'];
}

function liveWorker(worker) {
  return Boolean(worker.directoryHeld) || ['active', 'provisioning', 'stopping'].includes(worker.phase);
}

export async function updateProjectDirectory(service, input = {}) {
  const projectId = required(input.projectId, 'project identity', 200);
  const workingDirectory = required(input.workingDirectory, 'working directory', 32768);
  service.project(projectId);

  const checked = await service.desktop('check-directory', { workingDirectory });
  if (!checked || checked.allowed !== true) {
    const [code, message] = directoryRefusal(checked?.reason);
    fail(code, message);
  }
  const directory = await service.desktop('canonicalize', { workingDirectory });
  if (!directory || typeof directory.canonicalPath !== 'string' || !directory.canonicalPath || typeof directory.identity !== 'string' || !directory.identity) {
    fail('unavailable', 'The desktop did not prove this Project directory identity.');
  }

  return service.serial(async () => {
    const project = service.project(projectId);
    if (project.lifecycle === 'archived' || service.archiving?.has(project.id)) {
      fail('archived', 'Restore this Project before changing its directory.');
    }
    if (project.lifecycle !== 'ready') {
      fail('unavailable', 'Wait until this Project is ready before changing its directory.');
    }
    if (directory.identity === project.directoryIdentity) {
      return { project: copy(project) };
    }
    if (service.state().projects.some(item => item.id !== project.id && item.directoryIdentity === directory.identity)) {
      fail('directory_in_use', 'Another Project already uses this directory. Choose a different folder.');
    }
    if (service.state().workers.some(worker => worker.projectId === project.id && liveWorker(worker))) {
      fail('directory_busy', 'Stop background work before changing this Project directory.');
    }

    await service.write(state => {
      const row = state.projects.find(item => item.id === project.id);
      if (!row) fail('missing', 'Project does not exist.');
      if (row.lifecycle === 'archived' || service.archiving?.has(row.id)) fail('archived', 'Restore this Project before changing its directory.');
      if (row.lifecycle !== 'ready') fail('unavailable', 'Wait until this Project is ready before changing its directory.');
      if (row.directoryIdentity === directory.identity) return;
      if (state.projects.some(item => item.id !== row.id && item.directoryIdentity === directory.identity)) {
        fail('directory_in_use', 'Another Project already uses this directory. Choose a different folder.');
      }
      if (state.workers.some(worker => worker.projectId === row.id && liveWorker(worker))) {
        fail('directory_busy', 'Stop background work before changing this Project directory.');
      }
      row.canonicalWorkingDirectory = directory.canonicalPath;
      row.directoryIdentity = directory.identity;
      row.updatedAt = Date.now();
    });

    const updated = service.project(project.id);
    if (updated.directoryIdentity !== directory.identity) {
      return { project: copy(updated) };
    }
    const root = await service.coordinator(updated);
    root.session.append('session/presentation', { owner: 'project', title: updated.title, workingDirectory: updated.canonicalWorkingDirectory });
    await service.ctx.sessions.flush(root.session);
    await service.notes(updated.id);
    return { project: copy(service.project(project.id)) };
  });
}
