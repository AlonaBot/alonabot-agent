'use strict';
window.personasPage = ({
  text, node, label, button, iconButton, emptyState, request, openDialog, field, markdownField,
  confirmDelete, card,
}) => {
  function editPersona(persona) {
    const fields = node('div'), name = node('input'), prompt = markdownField('prompt', persona?.prompt || '');
    name.type = 'text'; name.required = true; name.value = persona?.name || '';
    fields.append(field('name', name), prompt.row);
    openDialog(label(persona ? 'edit' : 'new_persona'), fields, () => {
      const payload = { name: name.value.trim(), prompt: prompt.editor.value };
      if (persona) payload.original_name = persona.name;
      return request(persona ? 'PUT' : 'POST', 'personas', payload);
    });
    prompt.start();
  }
  function personaCard(record) {
    return card({
      iconName: 'user-round', title: record.name, body: [node('p', record.prompt, 'summary')],
      meta: record.references.map(ref => node('span', `${ref.name} · ${ref.sessions} ${text('sessions')}`, 'ab-badge')),
      actions: [
        iconButton('edit', 'pencil', () => editPersona(record)),
        iconButton('delete', 'trash-2', () => confirmDelete(record.name, () => request('DELETE', `personas?${new URLSearchParams({ name: record.name })}`)), 'danger'),
      ],
    });
  }
  return {
    records: state => state.personas,
    card: personaCard,
    empty: () => emptyState('user-round', text('empty_personas'), text('empty_personas_hint')),
    actions(actions) {
      actions.append(button('new_persona', () => editPersona(), 'ab-btn-primary', 'plus'));
    },
  };
};
